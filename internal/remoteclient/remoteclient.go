// Package remoteclient is a client of remote-agent-server in Go. It does
// what the web client does, so tests and scripts can drive daemons through
// the server end to end.
package remoteclient

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/Lewin671/remote-agent/internal/netpolicy"
	"net/http"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/internal/e2e"
	"github.com/Lewin671/remote-agent/internal/outcome"
	"github.com/Lewin671/remote-agent/internal/protocol"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"
)

// Client is a logged-in client device.
type Client struct {
	Server   string
	DeviceID string
	token    string
	api      remoteagentv1connect.ClientServiceClient
	// CommandTTL is how long a command stays valid.
	CommandTTL time.Duration
	device     ed25519.PrivateKey
	endpoint   *deviceauth.Endpoint
	attemptsMu sync.Mutex
	attempts   *dispatchRegistry
	epochMu    sync.Mutex
	relayEpoch string
	http       *http.Client
}

// API is the raw client service. Its Forward bypasses dispatch tracking;
// subsequent high-level retries must supply MayHaveBeenDispatched.
func (c *Client) API() remoteagentv1connect.ClientServiceClient { return c.api }

// Machine is a decrypted machine.
type Machine struct {
	ID     string
	Online bool
	Meta   *pb.MachineMeta
}

// Machines lists machines with their metadata opened.
func (c *Client) Machines(ctx context.Context) ([]Machine, error) {
	res, err := c.api.ListMachines(ctx, connect.NewRequest(&pb.ListMachinesRequest{}))
	if err != nil {
		return nil, err
	}
	var out []Machine
	for _, m := range res.Msg.Machines {
		mm := Machine{ID: m.Id, Online: m.Online}
		if m.Meta != nil {
			meta := &pb.MachineMeta{}
			if _, err := c.openMessage(ctx, nil, m.Meta, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_MACHINE_META, MachineId: m.Id}, meta); err != nil {
				return nil, fmt.Errorf("machine %s: %w", m.Id, err)
			}
			mm.Meta = meta
		}
		out = append(out, mm)
	}
	return out, nil
}

// Session is a decrypted session.
type Session struct {
	MachineID string
	ID        string
	Key       []byte
	Info      *pb.Session
	LastSeq   uint64
}

// Sessions lists every session with its key and metadata opened, reading
// the listing page by page.
func (c *Client) Sessions(ctx context.Context) ([]Session, error) {
	var out []Session
	req := &pb.ListRemoteSessionsRequest{}
	for {
		res, err := c.api.ListRemoteSessions(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, err
		}
		for _, rs := range res.Msg.Sessions {
			s, err := c.OpenSessionContext(ctx, rs)
			if err != nil {
				return nil, err
			}
			out = append(out, s)
		}
		if res.Msg.Next == nil {
			return out, nil
		}
		req = &pb.ListRemoteSessionsRequest{After: res.Msg.Next}
	}
}

// OpenSession opens a session record.
func (c *Client) OpenSession(rs *pb.RemoteSession) (Session, error) {
	return c.OpenSessionContext(context.Background(), rs)
}

// OpenSessionContext opens a session record using ctx for any state sync.
func (c *Client) OpenSessionContext(ctx context.Context, rs *pb.RemoteSession) (Session, error) {
	s := Session{MachineID: rs.MachineId, ID: rs.SessionId, LastSeq: rs.LastSeq}
	h, key, err := c.openEnvelope(ctx, nil, rs.Key, true)
	if err != nil {
		return s, fmt.Errorf("session %s key: %w", rs.SessionId, err)
	}
	if err := e2e.Expect(h, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_SESSION_KEY, MachineId: rs.MachineId, SessionId: rs.SessionId}); err != nil {
		return s, err
	}
	s.Key = key
	if rs.Meta != nil {
		info := &pb.Session{}
		if _, err := c.openMessage(ctx, nil, rs.Meta, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_SESSION_META, MachineId: rs.MachineId, SessionId: rs.SessionId}, info); err != nil {
			return s, fmt.Errorf("session %s meta: %w", rs.SessionId, err)
		}
		s.Info = info
	}
	return s, nil
}

// Events returns all events after seq, opened and checked.
func (c *Client) Events(ctx context.Context, s Session, after uint64) ([]*pb.Event, error) {
	var out []*pb.Event
	for {
		res, err := c.api.GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{SessionId: s.ID, AfterSeq: after}))
		if err != nil {
			return nil, err
		}
		for _, se := range res.Msg.Events {
			e, err := c.OpenEventContext(ctx, s, se)
			if err != nil {
				return nil, err
			}
			if e.Seq != after+1 {
				return nil, fmt.Errorf("event %d follows %d", e.Seq, after)
			}
			after = e.Seq
			out = append(out, e)
		}
		if !res.Msg.More {
			return out, nil
		}
	}
}

// OpenEvent opens one stored event of s.
func (c *Client) OpenEvent(s Session, se *pb.StoredEvent) (*pb.Event, error) {
	return c.OpenEventContext(context.Background(), s, se)
}

// OpenEventContext opens one stored event of s using ctx for any state sync.
func (c *Client) OpenEventContext(ctx context.Context, s Session, se *pb.StoredEvent) (*pb.Event, error) {
	e := &pb.Event{}
	source := s.MachineID
	if c.endpoint != nil && s.Info != nil && len(se.Envelope.SecurityHeader) > 0 {
		h, err := devicesec.ParseHeader(se.Envelope.SecurityHeader)
		if err != nil {
			return nil, err
		}
		if h.Machine != source {
			pin, _, _ := c.endpoint.Snapshot()
			origins, err := e2e.MachineReplacementOrigins(pin.Account, source, c.endpoint.VerifiedStates(), s.Info.MachineReplacements)
			if err != nil || !origins[h.Machine] {
				return nil, e2e.ErrPlace
			}
			source = h.Machine
		}
	}
	if _, err := c.openMessage(ctx, s.Key, se.Envelope, &pb.Header{
		Kind: pb.PayloadKind_PAYLOAD_KIND_EVENT, MachineId: source, SessionId: s.ID, Seq: se.Seq,
	}, e); err != nil {
		return nil, fmt.Errorf("event %d: %w", se.Seq, err)
	}
	if e.Seq != se.Seq || e.SessionId != s.ID {
		return nil, e2e.ErrPlace
	}
	return e, nil
}

// OpenSnapshot opens and validates a session history snapshot envelope for s.
func (c *Client) OpenSnapshot(s Session, env *pb.Envelope) (*pb.SessionHistorySnapshot, error) {
	return c.OpenSnapshotContext(context.Background(), s, env)
}

// OpenSnapshotContext opens and validates a session history snapshot envelope
// for s using ctx for any state sync.
func (c *Client) OpenSnapshotContext(ctx context.Context, s Session, env *pb.Envelope) (*pb.SessionHistorySnapshot, error) {
	if env == nil || len(env.SecurityHeader) == 0 {
		return nil, devicesec.ErrInvalid
	}
	sh, err := devicesec.ParseHeader(env.SecurityHeader)
	if err != nil {
		return nil, err
	}
	source := s.MachineID
	if c.endpoint != nil && s.Info != nil && sh.Machine != source {
		pin, _, _ := c.endpoint.Snapshot()
		origins, err := e2e.MachineReplacementOrigins(pin.Account, source, c.endpoint.VerifiedStates(), s.Info.MachineReplacements)
		if err != nil || !origins[sh.Machine] {
			return nil, e2e.ErrPlace
		}
		source = sh.Machine
	}
	snap := &pb.SessionHistorySnapshot{}
	if _, err := c.openMessage(ctx, s.Key, env, &pb.Header{
		Kind:      pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT,
		MachineId: source,
		SessionId: s.ID,
		Seq:       sh.Seq,
	}, snap); err != nil {
		return nil, err
	}
	if snap.ThroughSeq != sh.Seq {
		return nil, devicesec.ErrInvalid
	}
	return snap, nil
}

// NewRequestID returns a random request ID.
func NewRequestID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// CommandError is an error the daemon reported for a command.
type CommandError struct {
	Code, Message   string
	FromDaemon      bool
	ReadOnly        bool
	Outcome         outcome.Category
	ConflictKind    string
	ResultAvailable bool
	cause           error
}

func (e *CommandError) Error() string { return e.Code + ": " + e.Message }
func (e *CommandError) Unwrap() error { return e.cause }

// Uncertain reports whether retrying must preserve the request ID and deadline.
// Local errors before dispatch are definite; unsigned transport failures are
// normalized to unknown by Forward. Authentication cannot settle interruption.
func Uncertain(err error) bool {
	var ce *CommandError
	if !errors.As(err, &ce) {
		return false
	}
	return ce.Outcome == outcome.Unknown || ce.ConflictKind == "identity" || ce.Outcome == outcome.Executed && !ce.ResultAvailable
}

// Seal prepares a new authorization once. Retain its envelope for retries;
// use Forward (or Reseal for a new content key), never encode the Command again.
func (c *Client) Seal(machineID, sessionID, requestID string, deadline time.Time, cmd *pb.Command) (*pb.Envelope, error) {
	if cmd.ProtocolVersion == 0 {
		cmd.ProtocolVersion = protocol.PeerVersion
	}
	plain, err := proto.Marshal(cmd)
	if err != nil {
		return nil, err
	}
	prepare := c.endpoint.Prepare
	if devicesec.IsRawCommand(cmd) {
		prepare = c.endpoint.PrepareUncompressed
	}
	wire, err := prepare(devicesec.Header{Kind: 5, Purpose: devicesec.Command, Machine: machineID, Session: sessionID, Request: requestID, Deadline: uint64(deadline.UnixMilli())}, nil, plain)
	if err != nil {
		return nil, err
	}
	env, err := deviceauth.Envelope(wire)
	if err != nil {
		return nil, err
	}
	header, err := devicesec.ParseHeader(wire.Header)
	if err != nil {
		return nil, err
	}
	// plain is the original uncompressed command; compression is not identity.
	header.Compression = 0
	key, _, err := deviceauth.RequestIdentity(header, plain)
	if err != nil {
		return nil, err
	}
	c.rememberFirstSeal(string(key[:]), env, header.Deadline)
	return env, nil
}

// Do sends cmd to the session's machine and returns the opened result.
func (c *Client) Do(ctx context.Context, s Session, cmd *pb.Command) (*pb.CommandResult, error) {
	env, err := c.Seal(s.MachineID, s.ID, NewRequestID(), time.Now().Add(c.CommandTTL), cmd)
	if err != nil {
		return nil, err
	}
	return c.Forward(ctx, s.MachineID, env)
}

// DoMachine sends a command for the machine itself, such as creating a
// session; its header names no session.
func (c *Client) DoMachine(ctx context.Context, machineID string, cmd *pb.Command) (*pb.CommandResult, error) {
	env, err := c.Seal(machineID, "", NewRequestID(), time.Now().Add(c.CommandTTL), cmd)
	if err != nil {
		return nil, err
	}
	return c.Forward(ctx, machineID, env)
}

// Forward sends a sealed command and opens the result. With no explicit history,
// only the unchanged envelope first returned by this Client's Seal is known new.
// Restored, re-sealed or externally supplied envelopes may have been dispatched.
// NeverDispatched explicitly asserts otherwise; it cannot erase evidence already
// observed by this Client. Raw API retries should use MayHaveBeenDispatched.
func (c *Client) Forward(ctx context.Context, machineID string, env *pb.Envelope, prior ...DispatchEvidence) (answer *pb.CommandResult, failure error) {
	call := c.openCall(env, prior)
	defer func() {
		call.close()
		if failure != nil && call.uncertain() {
			var ce *CommandError
			if errors.As(failure, &ce) && (ce.Outcome == outcome.Unknown || ce.FromDaemon && ce.Outcome != outcome.NotSent) {
				return
			}
			failure = &CommandError{Code: "unknown_outcome", Message: failure.Error(), Outcome: outcome.Unknown, cause: failure}
		}
	}()
	if len(prior) > 1 || len(prior) == 1 && prior[0] != MayHaveBeenDispatched && prior[0] != NeverDispatched {
		return nil, devicesec.ErrInvalid
	}
	if env == nil {
		return nil, devicesec.ErrInvalid
	}
	h := &pb.Header{}
	if err := proto.Unmarshal(env.Header, h); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	wire, err := deviceauth.FromEnvelope(env)
	if err != nil {
		return nil, err
	}
	header, plain, err := c.endpoint.Open(wire, nil, false, uint64(time.Now().UnixMilli()))
	if err != nil {
		return nil, err
	}
	key, payload, err := deviceauth.RequestIdentity(header, plain)
	if err != nil {
		return nil, err
	}
	// History belongs to the logical request key, including across re-sealing
	// or a conflicting payload. A changed payload must not reset its prior.
	// Epoch discovery carries no command. Its errors settle this call only.
	epoch, err := c.RelayEpoch(ctx)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// A caller may retain this envelope across Sync or another path's recovery.
	// Reuse the original authorized bytes, never a re-encoded Command.
	_, head, _ := c.endpoint.Snapshot()
	headHash, err := head.Hash()
	if err != nil {
		return nil, err
	}
	if header.State != headHash {
		env, err = c.Reseal(env)
		if err != nil {
			return nil, err
		}
	}
	delivery := call.delivery()
	attempt := NewRequestID()
	req := connect.NewRequest(&pb.ForwardRequest{MachineId: machineID, Command: env, AttemptId: attempt, RelayEpoch: epoch})
	req.Header().Set("Remote-Agent-Attempt", attempt)
	delivery.dispatch()
	res, err := c.api.Forward(ctx, req)
	if err != nil {
		var ce *connect.Error
		if errors.As(err, &ce) {
			for _, detail := range ce.Details() {
				value, e := detail.Value()
				if d, ok := value.(*pb.NotForwarded); e == nil && ok && d.AttemptId == attempt && d.RelayEpoch == epoch {
					category := outcome.NotSent
					if delivery.notForwarded() {
						category = outcome.Unknown
					}
					return nil, &CommandError{Code: ce.Code().String(), Message: ce.Message(), Outcome: category}
				}
			}
		}
		return nil, &CommandError{Code: "unknown_outcome", Message: "the relay supplied no authenticated outcome; retry the same request", Outcome: outcome.Unknown}
	}
	out := &pb.CommandResult{}
	if _, err := c.openMessage(ctx, nil, res.Msg.Result, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_COMMAND_RESULT, MachineId: machineID, SessionId: h.SessionId, RequestId: h.RequestId}, out); err != nil ||
		!bytes.Equal(out.RequestKeyHash, key[:]) || !bytes.Equal(out.PayloadHash, payload[:]) || res.Msg.AttemptId != attempt || out.Outcome != res.Msg.Outcome || out.Reason != res.Msg.Reason {
		return nil, &CommandError{Code: "unknown_outcome", Message: "the command result failed authentication; retry the same request", Outcome: outcome.Unknown}
	}
	category := outcome.Verify(out, key[:], payload[:], res.Msg.Outcome, res.Msg.Reason, false)
	if category == outcome.NotSent {
		if delivery.notForwarded() {
			category = outcome.Unknown
		}
	}
	if category != outcome.Executed || !out.ResultAvailable || out.ErrorCode != "" {
		return out, &CommandError{Code: out.ErrorCode, Message: out.ErrorMessage, FromDaemon: true, ReadOnly: deviceauth.ReadOnlyCommand(header, plain), Outcome: category, ConflictKind: out.ConflictKind, ResultAvailable: out.ResultAvailable}
	}
	return out, nil
}

// Stream opens the push stream. Frames arrive on the returned channel,
// which is closed when the stream ends.
func (c *Client) Stream(ctx context.Context) (<-chan *pb.ServerFrame, error) {
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(c.Server, "http")+"/v1/stream", &websocket.DialOptions{HTTPClient: netpolicy.Client(time.Minute)})
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(4 << 20)
	hello, _ := proto.Marshal(&pb.PeerFrame{Kind: &pb.PeerFrame_Hello{Hello: &pb.StreamHello{Token: c.token}}})
	if err := ws.Write(ctx, websocket.MessageBinary, hello); err != nil {
		ws.CloseNow()
		return nil, err
	}
	out := make(chan *pb.ServerFrame, 64)
	ready := make(chan error, 1)
	go func() {
		defer close(out)
		defer ws.CloseNow()
		first := true
		for {
			_, b, err := ws.Read(ctx)
			if err != nil {
				if first {
					ready <- err
				}
				return
			}
			f := &pb.ServerFrame{}
			if err := proto.Unmarshal(b, f); err != nil {
				if first {
					ready <- fmt.Errorf("stream frame: %w", err)
				}
				return
			}
			if first {
				first = false
				if f.GetReady() == nil {
					ready <- errors.New("stream not ready")
					return
				}
				ready <- nil
				continue
			}
			select {
			case out <- f:
			case <-ctx.Done():
				return
			}
		}
	}()
	select {
	case err := <-ready:
		if err != nil {
			return nil, err
		}
	case <-ctx.Done():
		ws.CloseNow()
		return nil, ctx.Err()
	}
	return out, nil
}

// Term is an open terminal stream.
type Term struct {
	c      *Client
	s      Session
	ws     *websocket.Conn
	stream string
	last   uint64

	mu  sync.Mutex // orders sends so frames leave in seq order
	seq uint64
}

// OpenTerminal joins a session's terminal stream.
func (c *Client) OpenTerminal(ctx context.Context, s Session) (*Term, error) {
	stream := NewRequestID()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(c.Server, "http")+"/v1/term", &websocket.DialOptions{HTTPClient: netpolicy.Client(time.Minute)})
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(4 << 20)
	hello, _ := proto.Marshal(&pb.TermHello{Token: c.token, StreamId: stream, MachineId: s.MachineID})
	if err := ws.Write(ctx, websocket.MessageBinary, hello); err != nil {
		ws.CloseNow()
		return nil, err
	}
	if _, err := c.Do(ctx, s, &pb.Command{Kind: &pb.Command_OpenTerminal{OpenTerminal: &pb.OpenTerminalRequest{SessionId: s.ID, StreamId: stream}}}); err != nil {
		ws.CloseNow()
		return nil, err
	}
	return &Term{c: c, s: s, ws: ws, stream: stream}, nil
}

// Read returns the next frame from the daemon.
func (t *Term) Read(ctx context.Context) (*pb.TerminalFrame, error) {
	_, b, err := t.ws.Read(ctx)
	if err != nil {
		return nil, err
	}
	env := &pb.Envelope{}
	if err := proto.Unmarshal(b, env); err != nil {
		return nil, err
	}
	f := &pb.TerminalFrame{}
	h, err := t.c.openMessage(ctx, t.s.Key, env, &pb.Header{
		Kind: pb.PayloadKind_PAYLOAD_KIND_TERMINAL_OUTPUT, MachineId: t.s.MachineID, SessionId: t.s.ID, RequestId: t.stream,
	}, f)
	if err != nil {
		return nil, err
	}
	if h.Seq <= t.last {
		return nil, errors.New("terminal frame out of order")
	}
	t.last = h.Seq
	return f, nil
}

// Send seals and sends a frame to the daemon.
func (t *Term) Send(ctx context.Context, f *pb.TerminalFrame) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.seq++
	return t.send(ctx, t.seq, f)
}

// SendRaw sends a frame with the given sequence number, for tests.
func (t *Term) SendRaw(ctx context.Context, seq uint64, f *pb.TerminalFrame) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.send(ctx, seq, f)
}

func (t *Term) send(ctx context.Context, seq uint64, f *pb.TerminalFrame) error {
	purpose := devicesec.TerminalInput
	switch f.Kind.(type) {
	case *pb.TerminalFrame_Resize:
		purpose = devicesec.TerminalResize
	case *pb.TerminalFrame_HistoryRequest:
		purpose = devicesec.TerminalHistory
	}
	plain, err := proto.Marshal(f)
	if err != nil {
		return err
	}
	wire, err := t.c.endpoint.Prepare(devicesec.Header{Kind: 8, Purpose: purpose, Machine: t.s.MachineID, Session: t.s.ID, Request: t.stream, Seq: seq, Deadline: uint64(time.Now().Add(time.Minute).UnixMilli())}, t.s.Key, plain)
	if err != nil {
		return err
	}
	env, err := deviceauth.Envelope(wire)
	if err != nil {
		return err
	}
	b, _ := proto.Marshal(env)
	return t.ws.Write(ctx, websocket.MessageBinary, b)
}

// Close leaves the stream.
func (t *Term) Close() { t.ws.Close(websocket.StatusNormalClosure, "") }

// Image fetches and opens the display copy of an image in s. expired
// reports that the server no longer has it.
func (c *Client) Image(ctx context.Context, s Session, imageID string) (img *pb.ImagePayload, expired bool, err error) {
	res, err := c.api.GetImage(ctx, connect.NewRequest(&pb.GetImageRequest{SessionId: s.ID, ImageId: imageID}))
	if err != nil {
		return nil, false, err
	}
	if res.Msg.Expired {
		return nil, true, nil
	}
	img = &pb.ImagePayload{}
	if _, err := c.openMessage(ctx, s.Key, res.Msg.Image, &pb.Header{
		Kind: pb.PayloadKind_PAYLOAD_KIND_IMAGE, MachineId: s.MachineID, SessionId: s.ID, RequestId: imageID,
	}, img); err != nil {
		return nil, false, err
	}
	return img, false, nil
}

func (c *Client) Close() error {
	c.attemptsMu.Lock()
	registry := c.attempts
	c.attemptsMu.Unlock()
	if registry != nil {
		registry.sweep()
	}
	return c.endpoint.Close()
}

// NewClient wraps an existing endpoint and token.
func NewClient(server, token, deviceID string, endpoint *deviceauth.Endpoint) *Client {
	hc := netpolicy.Client(time.Minute)
	c := &Client{Server: server, DeviceID: deviceID, token: token, endpoint: endpoint, CommandTTL: time.Minute}
	c.bindHTTP(hc)
	c.api = remoteagentv1connect.NewClientServiceClient(hc, server, connect.WithInterceptors(bearerToken(token)))
	return c
}

// Sync pulls states after the local head. An unknown state is fetched
// immediately before an envelope is retried.
func (c *Client) Sync(ctx context.Context) error {
	for page := 0; page < devicesec.MaxStates; page++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := c.endpoint.Touch(uint64(time.Now().UnixMilli())); err != nil {
			return err
		}
		head := c.endpoint.HeadEpoch()
		res, err := c.api.GetSecurityStates(ctx, connect.NewRequest(&pb.GetSecurityStatesRequest{AfterEpoch: head, Limit: 8}))
		if err != nil {
			return err
		}
		installLease := func() error {
			if len(res.Msg.Lease) == 0 {
				return nil
			}
			l, err := devicesec.ParseLease(res.Msg.Lease)
			if err != nil {
				return err
			}
			return c.endpoint.InstallLease(l, uint64(time.Now().UnixMilli()))
		}
		if len(res.Msg.States) == 0 {
			if res.Msg.HeadEpoch > head {
				return devicesec.ErrStale
			}
			return installLease()
		}
		states := make([]devicesec.State, 0, len(res.Msg.States))
		proofs := make([]*devicesec.RecoveryStatement, 0, len(res.Msg.States))
		for _, in := range res.Msg.States {
			st, err := devicesec.ParseState(in.State)
			if err != nil {
				return err
			}
			var proof *devicesec.RecoveryStatement
			if len(in.Recovery) > 0 {
				p, err := devicesec.ParseRecoveryStatement(in.Recovery)
				if err != nil {
					return err
				}
				proof = &p
			}
			states = append(states, st)
			proofs = append(proofs, proof)
		}
		if err := c.endpoint.Install(states, proofs); err != nil {
			return err
		}
		newHead := c.endpoint.HeadEpoch()
		if res.Msg.HeadEpoch > newHead {
			if newHead <= head {
				return devicesec.ErrStale
			}
			continue
		}
		return installLease()
	}
	return devicesec.ErrCapacity
}

func (c *Client) openEnvelope(ctx context.Context, seed []byte, env *pb.Envelope, history bool) (*pb.Header, []byte, error) {
	wire, err := deviceauth.FromEnvelope(env)
	if err != nil {
		return nil, nil, err
	}
	h, plain, err := c.endpoint.Open(wire, seed, false, uint64(time.Now().UnixMilli()))
	if errors.Is(err, deviceauth.ErrUnknown) {
		if serr := c.Sync(ctx); serr != nil {
			return nil, nil, serr
		}
		h, plain, err = c.endpoint.Open(wire, seed, false, uint64(time.Now().UnixMilli()))
	}
	if err != nil {
		return nil, nil, err
	}
	plain, err = deviceauth.Unpack(h, plain)
	if err != nil {
		return nil, nil, err
	}
	return deviceauth.Projection(h), plain, nil
}
func (c *Client) openMessage(ctx context.Context, seed []byte, env *pb.Envelope, want *pb.Header, m proto.Message) (*pb.Header, error) {
	history := true // Delayed results keep exact request/stream/sequence provenance.
	h, plain, err := c.openEnvelope(ctx, seed, env, history)
	if err != nil {
		return nil, err
	}
	if err = e2e.Expect(h, want); err != nil {
		return nil, err
	}
	if proto.Unmarshal(plain, m) != nil {
		return nil, devicesec.ErrInvalid
	}
	return h, nil
}
