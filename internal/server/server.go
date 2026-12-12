// Package server implements remote-agent-server, the relay between
// clients and daemons. It authenticates devices, stores sealed events and
// forwards sealed commands. It never holds a key that opens an envelope,
// and it never logs envelope contents.
package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	connectcors "connectrpc.com/cors"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
)

// Config configures a Server.
type Config struct {
	// DBPath is the SQLite database file.
	DBPath string
	// SetupToken creates accounts of the owner's plan.
	SetupToken string
	// Signup decides who else may create accounts: SignupToken (the
	// default) only the holder of the setup token, SignupOpen anyone, with
	// a proof of work of SignupBits bits (20 by default).
	Signup     Signup
	SignupBits uint
	// MaxAccounts bounds the accounts on the relay: 1 by default with
	// SignupToken, 100 with SignupOpen.
	MaxAccounts int
	// TrustedProxies are the reverse proxies whose X-Forwarded-For gives
	// the client's address, for the limits per address.
	TrustedProxies []netip.Prefix
	// MinFreeBytes of free disk below which accounts stop growing; 0
	// turns the check off.
	MinFreeBytes int64
	// SweepInterval is how often streams of suspended or deleted accounts
	// are ended, 30 seconds by default.
	// AllowedOrigins are the web origins, like "http://localhost:5173",
	// allowed to call the API from a browser.
	AllowedOrigins []string
	// TokenTTL is how long a login lasts.
	TokenTTL time.Duration
	// ForwardTimeout bounds how long Forward waits for a daemon.
	ForwardTimeout time.Duration
	// PingInterval is how often stream connections are checked.
	PingInterval time.Duration
	// PongTimeout is how long a stream connection may leave a Ping
	// unanswered before it is dropped. It covers several TCP retransmissions
	// on a lossy intercontinental path, matching the clients' 15 s floor.
	PongTimeout time.Duration
	// FCMServiceAccount is the path of a Firebase service account key file
	// for Android pushes; empty turns FCM off.
	FCMServiceAccount string
	// ImageRetention is how long image display copies are kept, 30 days
	// by default; ImageQuota bounds the bytes of stored images, 1 GiB by
	// default.
	ImageRetention time.Duration
	ImageQuota     int64
	SweepInterval  time.Duration
	// StunURLs are the STUN servers ("stun:host:port", at most two) this
	// deployment offers devices for direct-path address discovery, sent in
	// Ready. Optional: with none, devices use no STUN and connect directly
	// only over addresses they already have, such as global IPv6.
	StunURLs []string
}

// Limits on what peers may send.
const (
	maxEnvelopeBytes = 1 << 20
	// Session plaintext is a 32-byte key or at most 64 KiB of metadata.
	// 4 KiB covers both headers, signature, nonce, AEAD tag and framing.
	maxSessionKeyEnvelopeBytes  = 4 << 10
	maxSessionMetaEnvelopeBytes = 68 << 10
	maxSessionResponseBytes     = 32 << 20
	maxUploadEvents             = 500
	maxRequestBytes             = 8 << 20
	maxAuthRequestBytes         = 16 << 10
	maxPairingRequestBytes      = 2 << 20
	maxFrameBytes               = 2 << 20
	defaultEventPage            = 200
	// Ended sessions per page of the listing.
	defaultSessionPage = 50
	maxSessionPage     = 200
	maxEventPage       = 1000
	// Bound memory as well as event count; legal envelopes can be 1 MiB.
	// A page is also what a client waits for before it shows anything
	// more, so it is kept to a few seconds of a slow link.
	maxEventPageBytes = 1 << 20
	// sendQueue is how many frames may wait for a slow stream peer before
	// it is disconnected; it catches up from history after reconnecting.
	// sendQueueBytes bounds their size as well: a frame of events can be
	// near 1 MiB. Shared broadcasts count against every recipient until
	// written, bounding distinct backlogs conservatively as well.
	sendQueue             = 256
	sendQueueBytes        = 16 << 20
	accountSendQueueBytes = 32 << 20
	relaySendQueueBytes   = 96 << 20
)

// Server is the relay.
type Server struct {
	cfg      Config
	store    *store
	hub      *hub
	term     *termHub
	push     *pusher
	pairing  *pairingService
	recovery *recoveryService

	stop       chan struct{}
	stopOnce   sync.Once
	ctx        context.Context
	cancel     context.CancelFunc
	activityMu sync.Mutex
	closing    bool
	activities sync.WaitGroup
	closeErr   error

	streamMu            sync.Mutex
	streams             map[string]map[*streamAuth]struct{}
	totalStreams        int
	accountStreams      map[string]int
	revokeEpoch         atomic.Uint64
	testAfterStreamAuth func() // Test-only hook invoked after stream auth, before acquiring streamMu.
	pendingStreamHellos chan struct{}
	rpcRequests         chan struct{}
	rpcAuthLookups      chan struct{}
	smallRPCRequests    chan struct{}
	forwardRPCRequests  chan struct{}
	rpcMu               sync.Mutex
	accountRPCRequests  map[string][3]int
	accountRPCWaiters   map[string][3]int
	accountRPCQueues    map[string][]*rpcWaiter
	rpcWaiterCount      int
	rpcWaiters          []*rpcWaiter

	challengeMu       sync.Mutex
	challenges        map[string]challenge
	challengeNodes    map[string]*challengeNode
	challengeHead     *challengeNode
	challengeTail     *challengeNode
	deviceChallenges  map[string][]string
	accountChallenges map[string][]string

	challengeRateMu    sync.Mutex
	challengeByAddr    map[string][]time.Time
	challengeRateSweep time.Time

	signup          *signupGuard
	diskLow         atomic.Bool
	forwardAttempts *attemptLedger
}

type challenge struct {
	deviceID, account string
	expires           time.Time
}

type challengeNode struct {
	key        string
	prev, next *challengeNode
}

// New opens the database and returns a server.
func New(cfg Config) (*Server, error) {
	if cfg.TokenTTL == 0 {
		cfg.TokenTTL = 30 * 24 * time.Hour
	}
	if cfg.ForwardTimeout == 0 {
		cfg.ForwardTimeout = 30 * time.Second
	}
	if cfg.PingInterval == 0 {
		cfg.PingInterval = time.Second
	}
	if cfg.PongTimeout == 0 {
		cfg.PongTimeout = 15 * time.Second
	}
	if cfg.ImageRetention == 0 {
		cfg.ImageRetention = defaultImageRetention
	}
	if cfg.ImageQuota == 0 {
		cfg.ImageQuota = defaultImageQuota
	}
	switch cfg.Signup {
	case "":
		cfg.Signup = SignupToken
	case SignupToken, SignupOpen:
	default:
		return nil, fmt.Errorf("unknown signup mode %q", cfg.Signup)
	}
	if cfg.MaxAccounts == 0 {
		cfg.MaxAccounts = 1
		if cfg.Signup == SignupOpen {
			cfg.MaxAccounts = 100
		}
	}
	if cfg.SignupBits == 0 {
		cfg.SignupBits = defaultSignupBits
	}
	if cfg.SweepInterval == 0 {
		cfg.SweepInterval = 30 * time.Second
	}
	st, err := openStore(cfg.DBPath)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{ctx: ctx, cancel: cancel, cfg: cfg, store: st, signup: newSignupGuard(), challenges: map[string]challenge{}, challengeNodes: map[string]*challengeNode{}, deviceChallenges: map[string][]string{}, accountChallenges: map[string][]string{}, challengeByAddr: map[string][]time.Time{}, streams: map[string]map[*streamAuth]struct{}{}, accountStreams: map[string]int{}, pendingStreamHellos: make(chan struct{}, maxPendingStreamHellos), rpcRequests: make(chan struct{}, maxConcurrentRPCRequests), rpcAuthLookups: make(chan struct{}, maxConcurrentRPCAuthLookups), smallRPCRequests: make(chan struct{}, maxConcurrentSmallRPCRequests), stop: make(chan struct{})}
	st.diskLow = &s.diskLow
	s.hub = newHub(s)
	s.forwardRPCRequests = make(chan struct{}, maxConcurrentForwardRequests)
	s.accountRPCRequests = make(map[string][3]int)
	s.accountRPCWaiters = make(map[string][3]int)
	s.accountRPCQueues = make(map[string][]*rpcWaiter)
	s.term = newTermHub(s)
	s.pairing = newPairingService(s)
	s.recovery = newRecoveryService(s)
	if s.push, err = newPusher(s); err != nil {
		cancel()
		st.Close()
		return nil, err
	}
	if err := s.seedSecurityChains(context.Background()); err != nil {
		cancel()
		st.Close()
		return nil, err
	}
	s.startWorker(func() { s.expireLoop(s.stop) })
	s.startWorker(func() { s.watchDisk(s.stop) })
	s.startWorker(func() { s.sweepAccounts(s.stop) })
	return s, nil
}

// Close cancels streams, requests and background work, waits for their
// completion, then closes storage. Concurrent callers share the result.
func (s *Server) Close() error {
	s.stopOnce.Do(func() {
		s.activityMu.Lock()
		s.closing = true
		s.cancel()
		close(s.stop)
		s.activityMu.Unlock()
		s.streamMu.Lock()
		for _, streams := range s.streams {
			for a := range streams {
				a.cancel()
			}
		}
		s.streamMu.Unlock()
		s.activities.Wait()
		s.closeErr = s.store.Close()
	})
	return s.closeErr
}

func (s *Server) beginActivity() bool {
	s.activityMu.Lock()
	defer s.activityMu.Unlock()
	if s.closing {
		return false
	}
	s.activities.Add(1)
	return true
}

func (s *Server) startWorker(fn func()) bool {
	if !s.beginActivity() {
		return false
	}
	go func() { defer s.activities.Done(); fn() }()
	return true
}

func (s *Server) trackRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.beginActivity() {
			http.Error(w, "server is shutting down", http.StatusServiceUnavailable)
			return
		}
		defer s.activities.Done()
		ctx, cancel := context.WithCancel(r.Context())
		stop := context.AfterFunc(s.ctx, cancel)
		defer stop()
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// Handler returns the HTTP handler serving the API and the stream.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	opts := []connect.HandlerOption{connect.WithReadMaxBytes(maxRequestBytes)}
	authed := append(opts, connect.WithInterceptors(s.authInterceptor()))
	mux.Handle(remoteagentv1connect.NewAuthServiceHandler(&authService{s: s}, connect.WithReadMaxBytes(maxAuthRequestBytes)))
	// Pairing authenticates per call: the joiner has no login yet.
	mux.Handle(remoteagentv1connect.NewPairingServiceHandler(s.pairing, connect.WithReadMaxBytes(maxPairingRequestBytes)))
	mux.Handle(remoteagentv1connect.NewRecoveryServiceHandler(s.recovery, connect.WithReadMaxBytes(maxRequestBytes)))
	mux.Handle(clientServiceHandler(&clientService{s: s}, authed...))
	mux.Handle(remoteagentv1connect.NewMachineServiceHandler(&machineService{s: s}, authed...))
	mux.HandleFunc("/v1/stream", s.hub.serve)
	mux.HandleFunc("/v1/term", s.term.serve)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	handler := s.trackRequests(s.cors(s.limitRPCRequests(mux, rpcBodyReadTimeout)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(relayEpochHeader, s.forwardAttempts.epoch)
		handler.ServeHTTP(w, r)
	})
}

// cors lets the allowed web origins call the API.
func (s *Server) cors(next http.Handler) http.Handler {
	allowed := map[string]bool{}
	for _, o := range s.cfg.AllowedOrigins {
		allowed[strings.TrimRight(o, "/")] = true
	}
	methods := strings.Join(connectcors.AllowedMethods(), ", ")
	headers := strings.Join(append(connectcors.AllowedHeaders(), "Authorization", attemptHeader), ", ")
	exposed := strings.Join(append(connectcors.ExposedHeaders(), relayEpochHeader), ", ")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && allowed[origin] {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Add("Vary", "Origin")
			h.Set("Access-Control-Expose-Headers", exposed)
			if r.Method == http.MethodOptions {
				h.Set("Access-Control-Allow-Methods", methods)
				h.Set("Access-Control-Allow-Headers", headers)
				h.Set("Access-Control-Max-Age", "7200")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// originPatterns are the allowed origins as host patterns for the
// WebSocket origin check.
func (s *Server) originPatterns() []string {
	var out []string
	for _, o := range s.cfg.AllowedOrigins {
		if u, err := url.Parse(o); err == nil && u.Host != "" {
			out = append(out, u.Host)
		}
	}
	return out
}

type ctxKey struct{}

// deviceFrom returns the authenticated device of a request.
func deviceFrom(ctx context.Context) *device {
	d, _ := ctx.Value(ctxKey{}).(*device)
	return d
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func newToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// authenticate resolves a bearer token to its device.
func (s *Server) authenticate(ctx context.Context, token string) (*device, error) {
	if token == "" {
		return nil, relayError(connect.CodeUnauthenticated, errors.New("missing token"), pb.RelayErrorReason_RELAY_ERROR_REASON_TOKEN_INVALID)
	}
	d, err := s.store.tokenDevice(ctx, hashToken(token))
	if err := rpcContextError(ctx); err != nil {
		return nil, err
	}
	if errors.Is(err, errNoRows) {
		return nil, relayError(connect.CodeUnauthenticated, errors.New("invalid or expired token"), pb.RelayErrorReason_RELAY_ERROR_REASON_TOKEN_INVALID)
	}
	if errors.Is(err, errSuspended) {
		return nil, relayError(connect.CodePermissionDenied, err, pb.RelayErrorReason_RELAY_ERROR_REASON_ACCOUNT_SUSPENDED)
	}
	if err != nil {
		return nil, internal(err)
	}
	return d, nil
}

// authenticateRPC reuses the pre-admission token lookup cached in ctx when no
// revocation occurred and the lookup is still fresh, avoiding a duplicate DB
// query on every authenticated RPC.
func (s *Server) authenticateRPC(ctx context.Context, token string) (*device, error) {
	if err := rpcContextError(ctx); err != nil {
		return nil, err
	}
	if pa, ok := ctx.Value(preliminaryAuthKey{}).(preliminaryAuth); ok &&
		pa.dev != nil &&
		token != "" &&
		pa.token == token &&
		s.store != nil &&
		pa.authEpoch == s.store.authEpoch.Load() &&
		pa.dev.expiresMs > nowMs() &&
		time.Since(pa.at) < preliminaryAuthMaxAge {
		return pa.dev, nil
	}
	return s.authenticate(ctx, token)
}

func (s *Server) authInterceptor() connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			if req.Spec().Procedure == remoteagentv1connect.ClientServiceForwardProcedure {
				body, ok := req.Any().(*pb.ForwardRequest)
				if !ok || body.RelayEpoch == "" || body.RelayEpoch != s.forwardAttempts.epoch {
					return nil, attemptUnknown("relay_restarted")
				}
			}
			token, _ := strings.CutPrefix(req.Header().Get("Authorization"), "Bearer ")
			d, err := s.authenticateRPC(ctx, token)
			if err != nil {
				return nil, entryRefusal(req, err)
			}
			if err := s.authorizeDevice(ctx, d, req.Spec().Procedure); err != nil {
				return nil, entryRefusal(req, err)
			}
			if req.Spec().Procedure == remoteagentv1connect.ClientServiceForwardProcedure {
				message, ok := req.Any().(*pb.ForwardRequest)
				if !ok {
					return nil, attemptUnknown("attempt_unsealed")
				}
				permit, err := s.prepareAttempt(d, message, req.Header().Get(attemptHeader))
				if err != nil {
					return nil, err
				}
				ctx = context.WithValue(ctx, attemptPermitKey{}, permit)
				if admission, ok := ctx.Value(rpcAdmissionKey{}).(*rpcAdmission); ok {
					if err := admission.forward(); err != nil {
						return nil, permit.refuse(err, "admission_refused")
					}
				}
			}
			return next(context.WithValue(ctx, ctxKey{}, d), req)
		}
	}
}

// internal logs err and hides it from the caller. Errors never carry
// content, only IDs, so logging them is safe.
func internal(err error) error {
	slog.Error("internal error", "err", err)
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

// Login challenges can be requested without logging in, so they are
// bounded: only registered devices get stored challenges, each at most
// maxDeviceChallenges and each account maxAccountChallenges, the oldest
// giving way, so that no account can take the others' logins. The relay
// holds the share of every account it may have, up to maxChallenges.
const (
	maxDeviceChallenges     = 8
	maxAccountChallenges    = 32
	maxChallenges           = 1 << 16
	challengesPerMinuteAddr = 120
	maxChallengeRateAddrs   = 4096
	challengeRateSweepEvery = 30 * time.Second
)

func (s *Server) allowChallenge(addr string) bool {
	now := time.Now()
	s.challengeRateMu.Lock()
	defer s.challengeRateMu.Unlock()
	if s.challengeByAddr == nil {
		s.challengeByAddr = make(map[string][]time.Time)
	}
	if now.Sub(s.challengeRateSweep) >= challengeRateSweepEvery {
		s.challengeRateSweep = now
		for a, ts := range s.challengeByAddr {
			live, _ := recent(ts, now, time.Minute, challengesPerMinuteAddr)
			if len(live) == 0 {
				delete(s.challengeByAddr, a)
			} else {
				s.challengeByAddr[a] = live
			}
		}
	}
	live, _ := recent(s.challengeByAddr[addr], now, time.Minute, challengesPerMinuteAddr)
	if len(live) == 0 {
		delete(s.challengeByAddr, addr)
		if len(s.challengeByAddr) >= maxChallengeRateAddrs {
			// Reclaim expired entries first and track the least-recently-active live
			// address in the same pass so rotating sources cannot grow unboundedly.
			var oldestAddr string
			var oldestTime time.Time
			for a, ts := range s.challengeByAddr {
				cur, _ := recent(ts, now, time.Minute, challengesPerMinuteAddr)
				if len(cur) == 0 {
					delete(s.challengeByAddr, a)
					continue
				}
				s.challengeByAddr[a] = cur
				last := cur[len(cur)-1]
				if oldestAddr == "" || last.Before(oldestTime) {
					oldestAddr = a
					oldestTime = last
				}
			}
			if len(s.challengeByAddr) >= maxChallengeRateAddrs && oldestAddr != "" {
				delete(s.challengeByAddr, oldestAddr)
			}
		}
	} else {
		s.challengeByAddr[addr] = live
	}
	if len(live) >= challengesPerMinuteAddr {
		return false
	}
	s.challengeByAddr[addr] = append(live, now)
	return true
}

func (s *Server) challengeRoom() int {
	return min(max(s.cfg.MaxAccounts, 1)*maxAccountChallenges, maxChallenges)
}

var errTooManyChallenges = errors.New("too many pending logins; try again in a minute")

func removeKey(keys []string, target string) []string {
	for i, k := range keys {
		if k == target {
			copy(keys[i:], keys[i+1:])
			keys[len(keys)-1] = ""
			return keys[:len(keys)-1]
		}
	}
	return keys
}

func (s *Server) unlinkChallengeNodeLocked(node *challengeNode) {
	if node == nil {
		return
	}
	if node.prev != nil {
		node.prev.next = node.next
	} else if s.challengeHead == node {
		s.challengeHead = node.next
	}
	if node.next != nil {
		node.next.prev = node.prev
	} else if s.challengeTail == node {
		s.challengeTail = node.prev
	}
	node.prev, node.next = nil, nil
}

func (s *Server) addChallengeLocked(key string, c challenge) {
	if s.challenges == nil {
		s.challenges = make(map[string]challenge)
	}
	if s.challengeNodes == nil {
		s.challengeNodes = make(map[string]*challengeNode)
	}
	if s.deviceChallenges == nil {
		s.deviceChallenges = make(map[string][]string)
	}
	if s.accountChallenges == nil {
		s.accountChallenges = make(map[string][]string)
	}
	s.challenges[key] = c
	node := &challengeNode{key: key, prev: s.challengeTail}
	if s.challengeTail != nil {
		s.challengeTail.next = node
	} else {
		s.challengeHead = node
	}
	s.challengeTail = node
	s.challengeNodes[key] = node
	s.deviceChallenges[c.deviceID] = append(s.deviceChallenges[c.deviceID], key)
	s.accountChallenges[c.account] = append(s.accountChallenges[c.account], key)
}

func (s *Server) deleteChallengeLocked(key string) {
	c, ok := s.challenges[key]
	if !ok {
		return
	}
	delete(s.challenges, key)
	if node, ok := s.challengeNodes[key]; ok {
		s.unlinkChallengeNodeLocked(node)
		delete(s.challengeNodes, key)
	}
	if rest := removeKey(s.deviceChallenges[c.deviceID], key); len(rest) == 0 {
		delete(s.deviceChallenges, c.deviceID)
	} else {
		s.deviceChallenges[c.deviceID] = rest
	}
	if rest := removeKey(s.accountChallenges[c.account], key); len(rest) == 0 {
		delete(s.accountChallenges, c.account)
	} else {
		s.accountChallenges[c.account] = rest
	}
}

func (s *Server) sweepChallengesLocked(now time.Time) {
	for s.challengeHead != nil {
		k := s.challengeHead.key
		c, ok := s.challenges[k]
		if !ok {
			node := s.challengeHead
			s.unlinkChallengeNodeLocked(node)
			delete(s.challengeNodes, k)
			continue
		}
		if !now.After(c.expires) {
			break
		}
		s.deleteChallengeLocked(k)
	}
}

func (s *Server) clearAccountChallenges(account string) {
	s.challengeMu.Lock()
	defer s.challengeMu.Unlock()
	keys := append([]string(nil), s.accountChallenges[account]...)
	for _, k := range keys {
		s.deleteChallengeLocked(k)
	}
}

// newChallenge issues a one-time login challenge for a registered device.
func (s *Server) newChallenge(deviceID, account string) ([]byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	s.challengeMu.Lock()
	defer s.challengeMu.Unlock()
	now := time.Now()
	s.sweepChallengesLocked(now)
	oldest := func(keys []string) string {
		o := keys[0]
		for _, k := range keys[1:] {
			if s.challenges[k].expires.Before(s.challenges[o].expires) {
				o = k
			}
		}
		return o
	}
	mine := s.deviceChallenges[deviceID]
	ours := s.accountChallenges[account]
	switch {
	case len(mine) >= maxDeviceChallenges:
		s.deleteChallengeLocked(oldest(mine))
	case len(ours) >= maxAccountChallenges:
		s.deleteChallengeLocked(oldest(ours))
	}
	if len(s.challenges) >= s.challengeRoom() {
		return nil, errTooManyChallenges
	}
	s.addChallengeLocked(string(b), challenge{deviceID: deviceID, account: account, expires: now.Add(time.Minute)})
	return b, nil
}

func (s *Server) pendingChallenges() int {
	s.challengeMu.Lock()
	defer s.challengeMu.Unlock()
	return len(s.challenges)
}

// takeChallenge consumes a challenge issued to deviceID.
func (s *Server) takeChallenge(deviceID string, b []byte) bool {
	s.challengeMu.Lock()
	defer s.challengeMu.Unlock()
	k := string(b)
	c, ok := s.challenges[k]
	if !ok {
		return false
	}
	s.deleteChallengeLocked(k)
	return subtle.ConstantTimeCompare([]byte(c.deviceID), []byte(deviceID)) == 1 && time.Now().Before(c.expires)
}
