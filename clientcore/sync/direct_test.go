package sync

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/outcome"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/transport"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/linkcore"
	"github.com/Lewin671/remote-agent/shared/peerwire"
	"google.golang.org/protobuf/proto"
)

func testSyncRandomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

type directTestActor struct {
	t        *testing.T
	id       string
	signPriv ed25519.PrivateKey
	signPub  [32]byte
	xPriv    *ecdh.PrivateKey
	xPub     [32]byte
}

func newDirectTestActor(t *testing.T, tag byte, role byte) *directTestActor {
	t.Helper()
	seed := sha256.Sum256([]byte{tag, role})
	signPriv := ed25519.NewKeyFromSeed(seed[:])
	signPub := signPriv.Public().(ed25519.PublicKey)
	xSeed := sha256.Sum256([]byte{tag, role, 0x55})
	xPriv, err := ecdh.X25519().NewPrivateKey(xSeed[:])
	if err != nil {
		t.Fatal(err)
	}
	idHash := sha256.Sum256(signPub)
	a := &directTestActor{
		t:        t,
		id:       hex.EncodeToString(idHash[:16]),
		signPriv: signPriv,
		xPriv:    xPriv,
	}
	copy(a.signPub[:], signPub)
	copy(a.xPub[:], xPriv.PublicKey().Bytes())
	return a
}

func (a *directTestActor) member(k devicesec.Kind) devicesec.Member {
	return devicesec.Member{ID: a.id, EdPublic: a.signPub, XPublic: a.xPub, Kind: k}
}

func makeDirectTestChain(
	t *testing.T,
	account string,
	dom [32]byte,
	client, daemon *directTestActor,
	now int64,
) (genHash, headHash [32]byte, epoch uint64, statesRaw [][]byte, leaseRaw []byte) {
	t.Helper()
	rec := newDirectTestActor(t, 99, 1)
	sec1 := bytes.Repeat([]byte{0x11}, 32)
	sec2 := bytes.Repeat([]byte{0x22}, 32)
	u0, err := devicesec.NewGenesis(account, dom, client.member(devicesec.Client), rec.signPub, sec1, uint64(now), syncTestHPKE{})
	if err != nil {
		t.Fatal(err)
	}
	sb0, _ := u0.SigningBytes()
	u0.Signature = ed25519.Sign(client.signPriv, sb0)
	s0Raw, _ := u0.MarshalBinary()
	s0, _ := devicesec.ParseState(s0Raw)
	genHash, _ = s0.Hash()

	u1, err := devicesec.NewMembershipState(s0, []devicesec.Member{client.member(devicesec.Client), daemon.member(devicesec.Machine)}, nil, sec1, sec2, uint64(now+1), syncTestHPKE{}, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sb1, _ := u1.SigningBytes()
	u1.Signature = ed25519.Sign(client.signPriv, sb1)
	s1Raw, _ := u1.MarshalBinary()
	s1, _ := devicesec.ParseState(s1Raw)
	headHash, _ = s1.Hash()

	l, err := devicesec.NewLease(s1, uint64(now+1))
	if err != nil {
		t.Fatal(err)
	}
	lb, _ := l.SigningBytes()
	l.Signature = ed25519.Sign(client.signPriv, lb)
	leaseRaw, _ = l.MarshalBinary()
	return genHash, headHash, s1.Core.Epoch, [][]byte{s0Raw, s1Raw}, leaseRaw
}

func (a *directTestActor) agree(peerX [32]byte) []byte {
	pk, err := ecdh.X25519().NewPublicKey(peerX[:])
	if err != nil {
		a.t.Fatal(err)
	}
	sec, err := a.xPriv.ECDH(pk)
	if err != nil {
		a.t.Fatal(err)
	}
	return sec
}

func testDirectSDP(seed int) []byte {
	var fp [95]byte
	pos := 0
	for i := 0; i < 32; i++ {
		if i > 0 {
			fp[pos] = ':'
			pos++
		}
		b := byte(seed*17 + i)
		const h = "0123456789ABCDEF"
		fp[pos] = h[b>>4]
		fp[pos+1] = h[b&0x0f]
		pos += 2
	}
	u := []byte("uf0000")
	u[2] = '0' + byte((seed/1000)%10)
	u[3] = '0' + byte((seed/100)%10)
	u[4] = '0' + byte((seed/10)%10)
	u[5] = '0' + byte(seed%10)
	return []byte("v=0\r\no=- 1 2 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\na=group:BUNDLE 0\r\nm=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\nc=IN IP4 0.0.0.0\r\na=ice-ufrag:" + string(u) + "\r\na=ice-pwd:pwdpwdpwdpwdpwdpwdpwdpwd\r\na=fingerprint:sha-256 " + string(fp[:]) + "\r\na=setup:actpass\r\na=mid:0\r\na=sctp-port:5000\r\n")
}

func directAckPayload(frame peerwire.Opened) []byte {
	sum := sha256.Sum256(frame.Payload)
	return peerwire.PB(
		peerwire.U(4, 2),
		peerwire.U(5, frame.Context.Seq),
		peerwire.B(6, sum[:]),
	)
}

type directSyncHarness struct {
	t         *testing.T
	eng       *Engine
	now       int64
	client    *directTestActor
	daemon    *directTestActor
	account   string
	domain    [32]byte
	genHash   [32]byte
	headHash  [32]byte
	headEpoch uint64
	statesRaw [][]byte
	leaseRaw  []byte
	codec     *peerwire.Codec
	daemonSec *linkcore.Session

	wantSeed     bool
	legacyDaemon bool
	readPCID     uint64
	bulkPCID     uint64
	termOpen     []string
	termWait     bool
}

func newDirectSyncHarness(t *testing.T) *directSyncHarness {
	t.Helper()
	now := int64(1_791_078_000_000)
	client := newDirectTestActor(t, 1, 1)
	daemon := newDirectTestActor(t, 2, 2)
	account := "00000000000000000000000000000001"
	domain := sha256.Sum256([]byte("direct-sync-domain"))
	genHash, headHash, headEpoch, statesRaw, leaseRaw := makeDirectTestChain(t, account, domain, client, daemon, now)
	codec, err := peerwire.NewCodec(account, domain, headHash, headEpoch, uint64(PeerVersion))
	if err != nil {
		t.Fatal(err)
	}
	return &directSyncHarness{
		t:         t,
		eng:       NewEngine(),
		now:       now,
		client:    client,
		daemon:    daemon,
		account:   account,
		domain:    domain,
		genHash:   genHash,
		headHash:  headHash,
		headEpoch: headEpoch,
		statesRaw: statesRaw,
		leaseRaw:  leaseRaw,
		codec:     codec,
	}
}

func (h *directSyncHarness) step(ev *corev1.Event) StepResult {
	h.t.Helper()
	ev.NowMs = h.now
	ev.MonoMs = h.now
	_, res := h.eng.HandleEvent(ev)
	return res
}

func (h *directSyncHarness) drainCryptoEffects(effs []*corev1.Effect) []*corev1.Effect {
	h.t.Helper()
	var out []*corev1.Effect
	queue := append([]*corev1.Effect(nil), effs...)
	for len(queue) > 0 {
		eff := queue[0]
		queue = queue[1:]
		out = append(out, eff)
		switch k := eff.GetSecurity().GetEffect().(type) {
		case *corev1.SecurityEffect_SecurityKeySign:
			sig := ed25519.Sign(h.client.signPriv, k.SecurityKeySign.Message)
			res := h.step(&corev1.Event{
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{SecurityKeySigned: &corev1.SecurityKeySignedEvent{OpId: k.SecurityKeySign.OpId, Signature: sig}}}},
			})
			queue = append(queue, res.Effects...)
		case *corev1.SecurityEffect_SecurityKeyAgree:
			peer, err := ecdh.X25519().NewPublicKey(k.SecurityKeyAgree.PeerPublic)
			if err != nil {
				h.t.Fatal(err)
			}
			shared, err := h.client.xPriv.ECDH(peer)
			if err != nil {
				h.t.Fatal(err)
			}
			res := h.step(&corev1.Event{
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeyAgreed{SecurityKeyAgreed: &corev1.SecurityKeyAgreedEvent{OpId: k.SecurityKeyAgree.OpId, Shared: shared}}}},
			})
			queue = append(queue, res.Effects...)
		}
	}
	return out
}

func (h *directSyncHarness) submitAndDrain(in SubmitCommandParams) (string, bool, []*corev1.Effect) {
	h.t.Helper()
	var reqID string
	var ok bool
	res := h.eng.Run(func(ctx *StepContext) {
		reqID, ok = h.eng.SubmitCommand(ctx, in)
	})
	return reqID, ok, h.drainCryptoEffects(res.Effects)
}

func (h *directSyncHarness) connectMainAndList(sessionID string) {
	h.t.Helper()
	// Preload entropy pool so sync never stalls on missing IDs/floats.
	h.step(&corev1.Event{
		RandomIds:  []string{"id1", "id2", "id3", "id4", "id5", "id6", "id7", "id8", "id9", "id10", "id11", "id12", "id13", "id14", "id15", "id16"},
		UnitFloats: []float64{0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5},
	})
	s1, err := devicesec.ParseState(h.statesRaw[len(h.statesRaw)-1])
	if err != nil {
		h.t.Fatal(err)
	}
	var sec2 [32]byte
	copy(sec2[:], bytes.Repeat([]byte{0x22}, 32))
	clientActor := syncTestActor{
		id:   h.client.id,
		ed:   h.client.signPriv,
		edP:  h.client.signPub[:],
		x:    h.client.xPriv,
		xPub: h.client.xPub,
	}
	daemonActor := syncTestActor{
		id:   h.daemon.id,
		ed:   h.daemon.signPriv,
		edP:  h.daemon.signPub[:],
		x:    h.daemon.xPriv,
		xPub: h.daemon.xPub,
	}
	rec := &security.PersistedRecord{
		Server: "https://relay.example.com",
		Pin: devicesec.Pin{
			Account: h.account,
			Domain:  h.domain,
			Genesis: h.genHash,
		},
		AccountPublicKey: append([]byte(nil), h.client.signPub[:]...),
		MemberID:         h.client.id,
		Member:           true,
		States:           h.statesRaw,
		Lease:            h.leaseRaw,
		ContentKeys: []security.ContentKeyEntry{{
			Epoch:  s1.Core.ContentEpoch,
			Secret: sec2,
		}},
	}
	bootstrapTestSecurityRecord(h.t, h.eng, clientActor, h.now, rec, "tok-1")
	res := h.step(&corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START}}}},
	})
	var legID uint64
	for _, eff := range res.Effects {
		if os := eff.GetTransport().GetOpenStream(); os != nil {
			legID = os.LegId
		}
		if sr := eff.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
			emptyStatesRaw, _ := proto.Marshal(&v1.GetSecurityStatesResponse{HeadEpoch: s1.Core.Epoch})
			h.step(&corev1.Event{
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: sr.OpId, ResponseBytes: emptyStatesRaw}}}},
			})
		}
	}
	res = h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: h.now}}}},
	})
	var machinesOp, sessionsOp, devicesOp uint64
	for _, eff := range res.Effects {
		if r := eff.GetTransport().GetRelayRpc(); r != nil {
			switch r.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_MACHINES:
				machinesOp = r.OpId
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS:
				sessionsOp = r.OpId
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES:
				devicesOp = r.OpId
			}
		}
	}
	mMeta := mustMarshal((&v1.MachineMeta{
		Hostname:        "Workstation",
		ProtocolVersion: PeerVersion,
		Capabilities:    &v1.MachineCapabilities{ImageUpload: true, FileUpload: true},
	}))
	sMeta := mustMarshal((&v1.Session{Id: sessionID, Cwd: "/tmp/proj", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING}))
	seed := bytes.Repeat([]byte{0x42}, 32)
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: machinesOp,
			ResponseBytes: testrelay.MarshalListMachinesResp([]*v1.Machine{{
				Id:     h.daemon.id,
				Online: true,
				Meta:   sealWireObj(h.t, daemonActor, h.domain, s1, sec2[:], nil, mMeta, devicesec.MachineMeta, h.daemon.id, "", "", 1),
			}}),
		}}}},
	})
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: sessionsOp,
			ResponseBytes: testrelay.MarshalListSessionsResp([]*v1.RemoteSession{{
				SessionId: sessionID,
				MachineId: h.daemon.id,
				LastSeq:   1,
				Key:       sealWireObj(h.t, daemonActor, h.domain, s1, sec2[:], nil, seed, devicesec.SessionKey, h.daemon.id, sessionID, "", 1),
				Meta:      sealWireObj(h.t, daemonActor, h.domain, s1, sec2[:], nil, sMeta, devicesec.SessionMeta, h.daemon.id, sessionID, "", 1),
			}}, nil),
		}}}},
	})
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:          devicesOp,
			ResponseBytes: testrelay.MarshalListDevicesResp(nil),
		}}}},
	})
	h.step(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: sessionID, Watched: true}}}},
	})
}

func (h *directSyncHarness) ensureSessionSeed(sid string) []byte {
	h.t.Helper()
	seed := bytes.Repeat([]byte{0x42}, 32)
	if _, ok := h.eng.secEngine.SessionSeed(sid); ok {
		return seed
	}
	s1, err := devicesec.ParseState(h.statesRaw[len(h.statesRaw)-1])
	if err != nil {
		h.t.Fatal(err)
	}
	sec := bytes.Repeat([]byte{0x22}, 32)
	daemonActor := syncTestActor{
		id:   h.daemon.id,
		ed:   h.daemon.signPriv,
		edP:  h.daemon.signPub[:],
		x:    h.daemon.xPriv,
		xPub: h.daemon.xPub,
	}
	keyEnv := sealWireObj(h.t, daemonActor, h.domain, s1, sec, nil, seed, devicesec.SessionKey, h.daemon.id, sid, "", 1)
	h.eng.Run(func(ctx *StepContext) {
		effs := h.eng.secEngine.OpenBatchTag(h.now, []security.OpenItem{{
			Env:             keyEnv,
			ExpectedPurpose: devicesec.SessionKey,
			MachineID:       h.daemon.id,
			SessionID:       sid,
			History:         true,
		}}, 0)
		h.eng.emitRawEffects(ctx, effs)
	})
	if _, ok := h.eng.secEngine.SessionSeed(sid); !ok {
		h.t.Fatalf("ensureSessionSeed(%s): SessionSeed not cached after OpenBatchTag", sid)
	}
	return seed
}

func (h *directSyncHarness) sealDirectEvent(sid string, seq uint64, signer *directTestActor) *v1.Envelope {
	h.t.Helper()
	seed := h.ensureSessionSeed(sid)
	s1, err := devicesec.ParseState(h.statesRaw[len(h.statesRaw)-1])
	if err != nil {
		h.t.Fatal(err)
	}
	sec := bytes.Repeat([]byte{0x22}, 32)
	actor := syncTestActor{
		id:   signer.id,
		ed:   signer.signPriv,
		edP:  signer.signPub[:],
		x:    signer.xPriv,
		xPub: signer.xPub,
	}
	evRaw := mustMarshal((&v1.Event{Seq: seq, SessionId: sid, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "e"}}}))
	return sealWireObj(h.t, actor, h.domain, s1, sec, seed, evRaw, devicesec.Event, h.daemon.id, sid, "", seq)
}

func (h *directSyncHarness) sealCommandResult(reqID, sid, out, reason string) *v1.Envelope {
	h.t.Helper()
	prep := h.eng.inFlightCmds[reqID]
	if prep == nil {
		h.t.Fatalf("missing inFlightCmds[%s]", reqID)
	}
	s1, err := devicesec.ParseState(h.statesRaw[len(h.statesRaw)-1])
	if err != nil {
		h.t.Fatal(err)
	}
	sec := bytes.Repeat([]byte{0x22}, 32)
	actor := syncTestActor{
		id:   h.daemon.id,
		ed:   h.daemon.signPriv,
		edP:  h.daemon.signPub[:],
		x:    h.daemon.xPriv,
		xPub: h.daemon.xPub,
	}
	resRaw := mustMarshal(&v1.CommandResult{
		Outcome:         out,
		Reason:          reason,
		RequestKeyHash:  prep.RequestKeyHash,
		PayloadHash:     prep.PayloadHash,
		ResultAvailable: true,
	})
	return sealWireObj(h.t, actor, h.domain, s1, sec, nil, resRaw, devicesec.Result, h.daemon.id, sid, reqID, 0)
}

func (h *directSyncHarness) sealSessionMeta(sid string, lastSeq uint64, updatedMs int64) *v1.RemoteSession {
	h.t.Helper()
	seed := h.ensureSessionSeed(sid)
	s1, err := devicesec.ParseState(h.statesRaw[len(h.statesRaw)-1])
	if err != nil {
		h.t.Fatal(err)
	}
	sec := bytes.Repeat([]byte{0x22}, 32)
	actor := syncTestActor{
		id:   h.daemon.id,
		ed:   h.daemon.signPriv,
		edP:  h.daemon.signPub[:],
		x:    h.daemon.xPriv,
		xPub: h.daemon.xPub,
	}
	smRaw := mustMarshal((&v1.Session{Id: sid, LastSeq: lastSeq, Status: v1.SessionStatus_SESSION_STATUS_RUNNING}))
	return &v1.RemoteSession{
		SessionId: sid,
		MachineId: h.daemon.id,
		LastSeq:   lastSeq,
		UpdatedMs: updatedMs,
		Key:       sealWireObj(h.t, actor, h.domain, s1, sec, nil, seed, devicesec.SessionKey, h.daemon.id, sid, "", 1),
		Meta:      sealWireObj(h.t, actor, h.domain, s1, sec, nil, smRaw, devicesec.SessionMeta, h.daemon.id, sid, "", 1),
	}
}

func connectDirectForExistingEngine(
	t *testing.T,
	eng *Engine,
	now int64,
	client, daemon *directTestActor,
) (readPCID uint64, updatedNow int64, harness *directSyncHarness) {
	t.Helper()
	account := "00000000000000000000000000000001"
	domain := sha256.Sum256([]byte("direct-sync-domain"))
	genHash, headHash, headEpoch, statesRaw, leaseRaw := makeDirectTestChain(t, account, domain, client, daemon, now)
	codec, err := peerwire.NewCodec(account, domain, headHash, headEpoch, uint64(PeerVersion))
	if err != nil {
		t.Fatal(err)
	}
	h := &directSyncHarness{
		t:         t,
		eng:       eng,
		now:       now,
		client:    client,
		daemon:    daemon,
		account:   account,
		domain:    domain,
		genHash:   genHash,
		headHash:  headHash,
		headEpoch: headEpoch,
		statesRaw: statesRaw,
		leaseRaw:  leaseRaw,
		codec:     codec,
	}
	h.driveDirectHandshake()
	return h.readPCID, h.now, h
}

func (h *directSyncHarness) driveDirectHandshake() {
	h.t.Helper()
	res := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
			TransportConfig: &corev1.TransportConfigEvent{
				Supported:       true,
				Account:         h.account,
				ProtocolVersion: PeerVersion,
				ServerHost:      "127.0.0.1",
				PlatformAgent:   "TestBrowser/1.0",
			},
		}}},
	})
	for _, eff := range res.Effects {
		if re := eff.GetLifecycle().GetRequestEntropy(); re != nil && re.MinRandomBytes > 0 {
			h.wantSeed = true
		}
	}
	if h.wantSeed {
		h.step(&corev1.Event{
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{EntropyProvided: &corev1.EntropyProvided{RandomBytes: testSyncRandomBytes(transport.CoordEntropyRefillBytes)}}}},
		})
	}
	h.eng.relayEpoch = "direct-test-epoch"
	if h.eng.cachedToken == "" {
		h.eng.cachedToken = "tok-direct"
	}
	h.step(&corev1.Event{
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{
				Account:      h.account,
				DeviceId:     h.client.id,
				InlineCrypto: true,
			},
		}}},
	})

	var signalsToDaemon [][]byte
	var daemonToClient [][]byte

	type pcRec struct {
		sdp       []byte
		remote    []byte
		connected bool
	}
	clientPCs := map[uint64]*pcRec{}
	daemonPCs := map[uint64]*pcRec{}
	daemonSDPs := map[uint64][]byte{}
	daemonInst := make([]byte, 16)
	daemonBoot := make([]byte, 32)
	for i := range daemonInst {
		daemonInst[i] = byte(10 + i)
		daemonBoot[i] = byte(40 + i)
	}
	daemonPub := peerwire.Public{ID: []byte(h.daemon.id), Role: 2, Instance: daemonInst, Boot: daemonBoot, Sign: h.daemon.signPub[:], Box: h.daemon.xPub[:]}
	clientMember := peerwire.Public{ID: []byte(h.client.id), Role: 1, Sign: h.client.signPub[:], Box: h.client.xPub[:]}
	var daemonCapSent bool

	var handleDaemonEffs func([]linkcore.Effect)
	handleDaemonEffs = func(effs []linkcore.Effect) {
		for _, e := range effs {
			switch e := e.(type) {
			case linkcore.SignFrame:
				sig := ed25519.Sign(h.daemon.signPriv, e.Message)
				handleDaemonEffs(h.daemonSec.Handle(linkcore.FrameSigned{Op: e.Op, Signature: sig}, uint64(h.now)))
			case linkcore.TransmitFrame:
				daemonToClient = append(daemonToClient, e.Raw)
			case linkcore.CreatePC:
				daemonPCs[e.ID] = &pcRec{}
				handleDaemonEffs(h.daemonSec.Handle(linkcore.PCCreated{ID: e.ID, OK: true}, uint64(h.now)))
			case linkcore.DescribePC:
				sdp := testDirectSDP(int(e.ID) + 200)
				daemonPCs[e.ID].sdp = sdp
				daemonSDPs[e.ID] = sdp
				handleDaemonEffs(h.daemonSec.Handle(linkcore.PCDescribed{ID: e.ID, SDP: sdp, OK: true}, uint64(h.now)))
				handleDaemonEffs(h.daemonSec.Handle(linkcore.PCLocalCandidate{ID: e.ID, Candidate: []byte("candidate:1 1 udp 2130706431 203.0.113.9 50001 typ srflx"), Valid: true}, uint64(h.now)))
				handleDaemonEffs(h.daemonSec.Handle(linkcore.PCLocalCandidate{ID: e.ID, End: true, Valid: true}, uint64(h.now)))
			case linkcore.SetRemotePC:
				daemonPCs[e.ID].remote = e.SDP
				handleDaemonEffs(h.daemonSec.Handle(linkcore.PCRemoteSet{ID: e.ID, OK: true}, uint64(h.now)))
			case linkcore.AddCandidatesPC:
				handleDaemonEffs(h.daemonSec.Handle(linkcore.PCCandidatesAdded{ID: e.ID, OK: true}, uint64(h.now)))
			case linkcore.HandleControl:
				if e.Frame.Type == 1 || e.Frame.Type == 15 {
					handleDaemonEffs(h.daemonSec.Handle(linkcore.ControlHandled{Op: e.Op, Type: 4, Body: directAckPayload(e.Frame)}, uint64(h.now)))
				} else {
					handleDaemonEffs(h.daemonSec.Handle(linkcore.ControlHandled{Op: e.Op, Type: 0}, uint64(h.now)))
				}
			case linkcore.ConfirmPC:
				if !daemonCapSent && e.Use == 1 {
					daemonCapSent = true
					mc := peerwire.PB(peerwire.U(2, 1), peerwire.U(13, 1), peerwire.U(23, 65536))
					cap14 := peerwire.PB(peerwire.B(1, make([]byte, 16)), peerwire.B(2, mc), peerwire.U(3, uint64(h.now+60_000)))
					handleDaemonEffs(h.daemonSec.Handle(linkcore.QueueControl{Type: 14, Body: cap14}, uint64(h.now)))
					capFields := []peerwire.Field{peerwire.B(1, make([]byte, 16)), peerwire.U(2, 15)}
					if !h.legacyDaemon {
						capFields = append(capFields,
							peerwire.U(2, 2), peerwire.U(2, 3), peerwire.U(2, 5), peerwire.U(2, 6),
							peerwire.U(2, 7), peerwire.U(2, 8), peerwire.U(2, 11), peerwire.U(2, 12),
						)
					}
					capFields = append(capFields, peerwire.U(4, uint64(h.now+60_000)), peerwire.U(5, 1), peerwire.U(6, 1048576))
					cap1 := peerwire.PB(capFields...)
					handleDaemonEffs(h.daemonSec.Handle(linkcore.QueueControl{Type: 1, Body: cap1}, uint64(h.now)))
				}
			}
		}
	}

	var drainEffects func([]*corev1.Effect)
	drainEffects = func(effs []*corev1.Effect) {
		for _, eff := range h.drainCryptoEffects(effs) {
			switch k := eff.GetTransport().GetEffect().(type) {
			case *corev1.TransportEffect_DirectSignalSend:
				raw := peerwire.PB(
					peerwire.B(1, []byte(h.client.id)),
					peerwire.B(2, k.DirectSignalSend.ToDevice),
					peerwire.U(3, uint64(k.DirectSignalSend.FrameClass)),
					peerwire.B(4, k.DirectSignalSend.FrameId),
					peerwire.B(5, k.DirectSignalSend.Sealed),
				)
				signalsToDaemon = append(signalsToDaemon, raw)
			case *corev1.TransportEffect_DirectPcCreate:
				c := k.DirectPcCreate
				clientPCs[c.PcId] = &pcRec{}
				if transport.Use(c.Use) == transport.UseRead {
					h.readPCID = c.PcId
				} else if transport.Use(c.Use) == transport.UseBulk {
					h.bulkPCID = c.PcId
				}
				drainEffects(h.step(&corev1.Event{
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcCreated{DirectPcCreated: &corev1.DirectPcCreatedEvent{PcId: c.PcId, Ok: true}}}},
				}).Effects)
			case *corev1.TransportEffect_DirectPcDescribe:
				d := k.DirectPcDescribe
				sdp := testDirectSDP(int(d.PcId))
				clientPCs[d.PcId].sdp = sdp
				drainEffects(h.step(&corev1.Event{
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcDescription{DirectPcDescription: &corev1.DirectPcDescriptionEvent{PcId: d.PcId, Sdp: sdp, Ok: true}}}},
				}).Effects)
				drainEffects(h.step(&corev1.Event{
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcLocalCandidate{DirectPcLocalCandidate: &corev1.DirectPcLocalCandidateEvent{PcId: d.PcId, Candidate: "candidate:1 1 udp 2130706431 203.0.113.5 50000 typ srflx"}}}},
				}).Effects)
				drainEffects(h.step(&corev1.Event{
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcLocalCandidate{DirectPcLocalCandidate: &corev1.DirectPcLocalCandidateEvent{PcId: d.PcId, EndOfCandidates: true}}}},
				}).Effects)
			case *corev1.TransportEffect_DirectPcSetRemote:
				sr := k.DirectPcSetRemote
				clientPCs[sr.PcId].remote = sr.Sdp
				drainEffects(h.step(&corev1.Event{
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcRemoteSet{DirectPcRemoteSet: &corev1.DirectPcRemoteSetEvent{PcId: sr.PcId, Ok: true}}}},
				}).Effects)
			case *corev1.TransportEffect_DirectPcAddCandidates:
				drainEffects(h.step(&corev1.Event{
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcCandidatesAdded{DirectPcCandidatesAdded: &corev1.DirectPcCandidatesAddedEvent{PcId: k.DirectPcAddCandidates.PcId, Ok: true}}}},
				}).Effects)
			case *corev1.TransportEffect_DirectDcReadStats:
				drainEffects(h.step(&corev1.Event{
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcStats{DirectDcStats: &corev1.DirectDcStatsEvent{
						PcId: k.DirectDcReadStats.PcId,
						Report: &corev1.DirectStatsReport{
							DtlsState: "connected",
							DcState:   "open",
							Pairs: []*corev1.DirectStatsPair{
								{LocalType: corev1.DirectCandType_DIRECT_CAND_TYPE_SRFLX, LocalFamily: corev1.DirectCandFamily_DIRECT_CAND_FAMILY_V4, RemoteType: corev1.DirectCandType_DIRECT_CAND_TYPE_SRFLX, RemoteFamily: corev1.DirectCandFamily_DIRECT_CAND_FAMILY_V4, Nominated: true, State: "succeeded", RequestsSent: 3, ResponsesReceived: 3, CurrentRttSeconds: 0.012, HasCurrentRtt: true},
							},
						},
					}}}},
				}).Effects)
			}
		}
	}

	recEffs := h.eng.secEngine.ApplyRecord(h.now, security.RecordUpdate{
		Direct:            true,
		PushSeq:           1,
		NetworkGeneration: 1,
		Account:           h.account,
		Domain:            h.domain[:],
		Genesis:           h.genHash[:],
		States:            h.statesRaw,
		Lease:             h.leaseRaw,
	})
	drainEffects(recEffs)
	drainEffects(h.eng.Run(func(ctx *StepContext) {
		h.eng.syncSecurityStateFromEngine(ctx, true)
	}).Effects)

	for step := 0; step < 40 && !h.eng.ensureTransportCoord().Ready(h.now, h.daemon.id, transport.Hint{Use: transport.UseRead}); step++ {
		for len(signalsToDaemon) > 0 {
			raw := signalsToDaemon[0]
			signalsToDaemon = signalsToDaemon[1:]
			if h.daemonSec == nil {
				opened, err := h.codec.Open(raw, clientMember, daemonPub, h.daemon.agree(h.client.xPub), uint64(h.now))
				if err != nil {
					h.t.Fatalf("daemon open initial: %v", err)
				}
				sess, initEffs, err := linkcore.NewSession(linkcore.SessionConfig{
					Self: daemonPub,
					Peer: peerwire.Public{
						ID:       []byte(h.client.id),
						Role:     1,
						Instance: opened.Context.SenderInstance,
						Boot:     opened.Context.SenderBoot,
						Sign:     h.client.signPub[:],
						Box:      h.client.xPub[:],
					},
					Shared:     h.daemon.agree(h.client.xPub),
					Codec:      h.codec,
					Connection: opened.Context.Connection,
					Deadline:   opened.Context.Deadline,
					Entropy:    rand.Reader,
					Allow:      func() bool { return true },
				}, false, uint64(h.now))
				if err != nil {
					h.t.Fatal(err)
				}
				h.daemonSec = sess
				handleDaemonEffs(initEffs)
			}
			handleDaemonEffs(h.daemonSec.Handle(linkcore.FrameReceived{Raw: raw}, uint64(h.now)))
		}
		for len(daemonToClient) > 0 {
			raw := daemonToClient[0]
			daemonToClient = daemonToClient[1:]
			drainEffects(h.step(&corev1.Event{
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectSignalReceived{DirectSignalReceived: &corev1.DirectSignalReceivedEvent{Raw: raw}}}},
			}).Effects)
		}
		for pcID, cpc := range clientPCs {
			for dID, dpc := range daemonPCs {
				if !cpc.connected && !dpc.connected && cpc.sdp != nil && string(dpc.remote) == string(cpc.sdp) && dpc.sdp != nil && string(cpc.remote) == string(dpc.sdp) {
					cpc.connected, dpc.connected = true, true
					drainEffects(h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcState{DirectPcState: &corev1.DirectPcStateEvent{PcId: pcID, Kind: corev1.DirectStateKind_DIRECT_STATE_KIND_CONN, Value: "connected"}}}},
					}).Effects)
					drainEffects(h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcState{DirectDcState: &corev1.DirectDcStateEvent{PcId: pcID, Open: true}}}},
					}).Effects)
					handleDaemonEffs(h.daemonSec.Handle(linkcore.PCStateChanged{ID: dID, State: linkcore.PCConnected, Valid: true}, uint64(h.now)))
				}
			}
		}
		h.now += 25
		engAt, engOK, sessAt, sessOK, _, _ := h.eng.ensureTransportCoord().NextTimers(h.now)
		if engOK && h.now >= engAt {
			drainEffects(h.step(&corev1.Event{
				Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{TimerFired: &corev1.TimerFiredEvent{
					TimerId: h.eng.timers[timerKey{kind: corev1.TimerKind_TIMER_KIND_DIRECT_ENGINE}].id,
					Kind:    corev1.TimerKind_TIMER_KIND_DIRECT_ENGINE,
				}}}},
			}).Effects)
		}
		if sessOK && h.now >= sessAt {
			drainEffects(h.step(&corev1.Event{
				Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{TimerFired: &corev1.TimerFiredEvent{
					TimerId: h.eng.timers[timerKey{kind: corev1.TimerKind_TIMER_KIND_DIRECT_SESSION}].id,
					Kind:    corev1.TimerKind_TIMER_KIND_DIRECT_SESSION,
				}}}},
			}).Effects)
		}
		if h.daemonSec != nil {
			handleDaemonEffs(h.daemonSec.Handle(linkcore.Tick{}, uint64(h.now)))
		}
	}
	if !h.eng.ensureTransportCoord().Ready(h.now, h.daemon.id, transport.Hint{Use: transport.UseRead}) {
		h.t.Fatalf("expected direct path ready after handshake, status=%+v", h.eng.ensureTransportCoord().Status(h.now, h.daemon.id))
	}
	if h.eng.machines[h.daemon.id] != nil && !h.eng.directReady[h.daemon.id] {
		h.t.Fatalf("expected directReady[%s]=true after handshake", h.daemon.id)
	}
}

func TestSyncDirectLifecycleEventsDualSendAndFallback(t *testing.T) {
	h := newDirectSyncHarness(t)
	const sid = "sess-1"
	h.connectMainAndList(sid)
	h.driveDirectHandshake()

	// 1) Pushed DirectEventsReceivedEvent requires valid confirmed PcId and trusted machine signer.
	badEnv := h.sealDirectEvent(sid, 1, h.client)
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectEventsReceived{
			DirectEventsReceived: &corev1.DirectEventsReceivedEvent{
				MachineId:    h.daemon.id,
				SessionId:    sid,
				PcId:         h.readPCID,
				RawEnvelopes: testrelay.MustRawSlice([]*v1.Envelope{badEnv}),
			},
		}}},
	})
	if buf := h.eng.Buffer(sid); buf != nil && buf.PrefixLen() != 0 {
		t.Fatalf("expected unauthorized sender to be rejected, got PrefixLen=%d", buf.PrefixLen())
	}
	goodEnv := h.sealDirectEvent(sid, 1, h.daemon)
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectEventsReceived{
			DirectEventsReceived: &corev1.DirectEventsReceivedEvent{
				MachineId:    h.daemon.id,
				SessionId:    sid,
				PcId:         h.readPCID,
				RawEnvelopes: testrelay.MustRawSlice([]*v1.Envelope{goodEnv}),
			},
		}}},
	})
	if buf := h.eng.Buffer(sid); buf == nil || buf.PrefixLen() != 1 {
		t.Fatalf("expected authorized direct push to ingest seq 1, got %v", buf)
	}

	// 2) Interactive command triggers dual-send (DIRECT + RELAY Forward); trusted direct outcome wins immediately.
	_, ok, effects2 := h.submitAndDrain(SubmitCommandParams{
		SlotKey:   "slot-send-1",
		MachineID: h.daemon.id,
		SessionID: sid,
		Command:   &v1.Command{Kind: &v1.Command_Send{Send: &v1.SendRequest{SessionId: sid, Text: "hi"}}},
	})
	if !ok {
		t.Fatal("expected SubmitCommand Send to dispatch")
	}
	var directEff *corev1.DispatchCommandEffect
	var relayRpc *corev1.RelayRpcEffect
	for _, eff := range effects2 {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil && dc.RouteLeg == corev1.CommandRouteLeg_COMMAND_ROUTE_LEG_DIRECT {
			directEff = dc
		}
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			relayRpc = r
		}
	}
	if directEff == nil || relayRpc == nil || directEff.DirectPcId != h.readPCID || directEff.DirectTicketId == 0 {
		t.Fatalf("expected both DIRECT and RELAY Forward legs, got direct=%v relay=%v", directEff, relayRpc)
	}
	outRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:         directEff.RequestId,
				AttemptId:         directEff.AttemptId,
				Source:            corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
				AttemptBound:      true,
				Signed:            true,
				HashesMatch:       true,
				OuterMatchesInner: true,
				OuterOutcome:      "executed",
				OuterReason:       "executed",
				RouteWasDirect:    true,
				DirectTicketId:    directEff.DirectTicketId,
				ElapsedMs:         14,
				ObservedBytes:     256,
				RawResult:         testrelay.MustRaw(&v1.CommandResult{Outcome: "executed", Reason: "executed", ResultAvailable: true}),
			},
		}}},
	})
	if len(outRes.Settled) != 1 || outRes.Settled[0].Category != outcome.Executed {
		t.Fatalf("expected immediate settlement from winning direct leg, got %+v", outRes.Settled)
	}

	// 3) Read command initially routes over DIRECT and falls back immediately to RELAY Forward on transport error.
	_, _, readEffects := h.submitAndDrain(SubmitCommandParams{
		MachineID: h.daemon.id,
		Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
	})
	var readDC *corev1.DispatchCommandEffect
	for _, eff := range readEffects {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil {
			readDC = dc
		}
	}
	if readDC == nil || readDC.RouteLeg != corev1.CommandRouteLeg_COMMAND_ROUTE_LEG_DIRECT {
		t.Fatalf("expected initial read attempt on DIRECT, got %+v", readDC)
	}
	fbRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:      readDC.RequestId,
				AttemptId:      readDC.AttemptId,
				Source:         corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT,
				NotForwarded:   true,
				RouteWasDirect: true,
				DirectTicketId: readDC.DirectTicketId,
				TransportCode:  "path_changed",
			},
		}}},
	})
	var fbRelay *corev1.RelayRpcEffect
	for _, eff := range fbRes.Effects {
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			fbRelay = r
		}
	}
	if fbRelay == nil {
		t.Fatalf("expected immediate RELAY Forward fallback, got %+v", fbRes.Effects)
	}

	// 4) Dual-send where direct fails: must wait for relay leg before settling.
	reqID4, _, effects4 := h.submitAndDrain(SubmitCommandParams{
		SlotKey:   "slot-send-2",
		MachineID: h.daemon.id,
		SessionID: sid,
		Command:   &v1.Command{Kind: &v1.Command_Send{Send: &v1.SendRequest{SessionId: sid, Text: "hi2"}}},
	})
	directEff, relayRpc = nil, nil
	for _, eff := range effects4 {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil && dc.RouteLeg == corev1.CommandRouteLeg_COMMAND_ROUTE_LEG_DIRECT {
			directEff = dc
		}
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			relayRpc = r
		}
	}
	waitRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:       directEff.RequestId,
				AttemptId:       directEff.AttemptId,
				Source:          corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT,
				NotForwarded:    true,
				RouteWasDirect:  true,
				DirectTicketId:  directEff.DirectTicketId,
				TransportCode:   "timeout",
				TransportDetail: "dc timeout",
			},
		}}},
	})
	if len(waitRes.Settled) != 0 {
		t.Fatalf("expected dual-send to wait for relay sibling, got %+v", waitRes.Settled)
	}
	var fwdReq4 v1.ForwardRequest
	_ = proto.Unmarshal(relayRpc.RequestBytes, &fwdReq4)
	winRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          relayRpc.OpId,
				ResponseBytes: testrelay.MarshalForwardResp(fwdReq4.AttemptId, "executed", "executed", h.sealCommandResult(reqID4, sid, "executed", "executed")),
			},
		}}},
	})
	if len(winRes.Settled) != 1 || winRes.Settled[0].Category != outcome.Executed {
		t.Fatalf("expected relay sibling to win after direct failure, got %+v", winRes.Settled)
	}

	// 5) Dual-send where both legs fail and direct handed off: must surface Unknown (prior).
	_, _, effects5 := h.submitAndDrain(SubmitCommandParams{
		SlotKey:   "slot-send-3",
		MachineID: h.daemon.id,
		SessionID: sid,
		Command:   &v1.Command{Kind: &v1.Command_Send{Send: &v1.SendRequest{SessionId: sid, Text: "hi3"}}},
	})
	directEff, relayRpc = nil, nil
	for _, eff := range effects5 {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil && dc.RouteLeg == corev1.CommandRouteLeg_COMMAND_ROUTE_LEG_DIRECT {
			directEff = dc
		}
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			relayRpc = r
		}
	}
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:      directEff.RequestId,
				AttemptId:      directEff.AttemptId,
				Source:         corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT,
				NotForwarded:   true,
				HandedOff:      true,
				RouteWasDirect: true,
				DirectTicketId: directEff.DirectTicketId,
				TransportCode:  "timeout",
			},
		}}},
	})
	bothFail := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:              relayRpc.OpId,
				ConnectCode:       9,
				DiagnosticMessage: "failed_precondition",
			},
		}}},
	})
	if len(bothFail.Settled) != 1 || bothFail.Settled[0].Category != outcome.Unknown {
		t.Fatalf("expected Unknown when direct handed off before both failed, got %+v", bothFail.Settled)
	}

	// 6) TerminalStreamEvent first close reopens immediately; second close backs off via TIMER_KIND_TERMINAL_REOPEN.
	termClosed1 := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalStream{
			TerminalStream: &corev1.TerminalStreamEvent{
				TerminalId: "term-1",
				Kind:       corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
				Opened:     true,
			},
		}}},
	})
	var immediateReopen bool
	for _, eff := range termClosed1.Effects {
		if tr := eff.GetTransport().GetTerminalReopen(); tr != nil && tr.TerminalId == "term-1" {
			immediateReopen = true
		}
	}
	if !immediateReopen {
		t.Fatal("expected immediate TerminalReopenEffect on first terminal close")
	}
	termClosed := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalStream{
			TerminalStream: &corev1.TerminalStreamEvent{
				TerminalId: "term-1",
				Kind:       corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
				Opened:     true,
			},
		}}},
	})
	var termTimerID uint64
	for _, eff := range termClosed.Effects {
		if st := eff.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_TERMINAL_REOPEN {
			termTimerID = st.TimerId
			h.now += st.DelayMs
		}
	}
	if termTimerID == 0 {
		t.Fatal("expected TIMER_KIND_TERMINAL_REOPEN scheduled after repeated terminal close")
	}
	termFired := h.step(&corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{
				TimerId: termTimerID,
				Kind:    corev1.TimerKind_TIMER_KIND_TERMINAL_REOPEN,
			},
		}}},
	})
	var reopened bool
	for _, eff := range termFired.Effects {
		if tr := eff.GetTransport().GetTerminalReopen(); tr != nil && tr.TerminalId == "term-1" {
			reopened = true
		}
	}
	if !reopened {
		t.Fatal("expected TerminalReopenEffect after timer fired")
	}

	// 7) D.5: PcId == 0 must be rejected even for trusted machine & valid seq.
	bufBefore := h.eng.Buffer(sid).PrefixLen()
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectEventsReceived{
			DirectEventsReceived: &corev1.DirectEventsReceivedEvent{
				MachineId:    h.daemon.id,
				SessionId:    sid,
				PcId:         0,
				Sender:       h.daemon.id,
				RawEnvelopes: testrelay.MustRawSlice([]*v1.Envelope{{Ciphertext: mustMarshal((&v1.Event{Seq: uint64(bufBefore + 1), SessionId: sid}))}}),
			},
		}}},
	})
	if h.eng.Buffer(sid).PrefixLen() != bufBefore {
		t.Fatalf("expected PcId=0 direct event to be rejected")
	}

	// 8) D.7 & D.9: ticket cleanup on relay failure / bulk failure / dual-send late direct failure,
	// GetBlobWriteStatus read hint, and DirectAuthorizeDone / DirectSecurityInstalled events.
	coord := h.eng.ensureTransportCoord()
	if got := routeHintFor(&v1.Command{Kind: &v1.Command_GetBlobWriteStatus{GetBlobWriteStatus: &v1.GetBlobWriteStatusRequest{}}}); got != corev1.CommandRouteHint_COMMAND_ROUTE_HINT_READ {
		t.Fatalf("expected READ hint for GetBlobWriteStatus, got %v", got)
	}

	// Capture baseline ticket count (e.g. unanswered GetLiveSnapshot poll from connectMainAndList).
	basePending := coord.PendingTicketCount()

	// Dual-send: Relay wins first, then Direct sibling fails late -> FailTicket runs & PendingTicketCount returns to basePending.
	reqIDLate, _, dsEffects := h.submitAndDrain(SubmitCommandParams{
		SlotKey:   "slot-late-fail",
		MachineID: h.daemon.id,
		SessionID: sid,
		Command:   &v1.Command{Kind: &v1.Command_Send{Send: &v1.SendRequest{SessionId: sid, Text: "race"}}},
	})
	var dLeg *corev1.DispatchCommandEffect
	var rLeg *corev1.RelayRpcEffect
	for _, eff := range dsEffects {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil && dc.RouteLeg == corev1.CommandRouteLeg_COMMAND_ROUTE_LEG_DIRECT {
			dLeg = dc
		}
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			rLeg = r
		}
	}
	if dLeg == nil || rLeg == nil || coord.PendingTicketCount() != basePending+1 {
		t.Fatalf("expected active direct ticket during dual-send, base=%d pending=%d", basePending, coord.PendingTicketCount())
	}
	var fwdReqLate v1.ForwardRequest
	_ = proto.Unmarshal(rLeg.RequestBytes, &fwdReqLate)
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          rLeg.OpId,
				ResponseBytes: testrelay.MarshalForwardResp(fwdReqLate.AttemptId, "executed", "executed", h.sealCommandResult(reqIDLate, sid, "executed", "executed")),
			},
		}}},
	})
	if len(h.eng.lateDirectTickets) != 1 {
		t.Fatalf("expected unfinished direct leg deferred to lateDirectTickets after relay win, got %+v", h.eng.lateDirectTickets)
	}
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:      dLeg.RequestId,
				AttemptId:      dLeg.AttemptId,
				Source:         corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT,
				NotForwarded:   true,
				RouteWasDirect: true,
				DirectTicketId: dLeg.DirectTicketId,
				TransportCode:  "timeout",
			},
		}}},
	})
	if len(h.eng.lateDirectTickets) != 0 || coord.PendingTicketCount() != basePending {
		t.Fatalf("expected late direct outcome to consume ticket and clear map, late=%d pending=%d base=%d", len(h.eng.lateDirectTickets), coord.PendingTicketCount(), basePending)
	}

	// Bulk transfer direct failure falls back to relay and releases tickets cleanly on completion.
	bulkReqID, bulkOK, bulkEffs := h.submitAndDrain(SubmitCommandParams{
		MachineID:   h.daemon.id,
		SessionID:   sid,
		BulkFileKey: sid + "/f-fail",
		BulkBytes:   128,
		Command: &v1.Command{
			Kind: &v1.Command_ReadBlobChunk{
				ReadBlobChunk: &v1.ReadBlobChunkRequest{
					Source: &v1.BlobReadSource{
						Source: &v1.BlobReadSource_SharedFile{
							SharedFile: &v1.SharedFileSource{SessionId: sid, FileId: "f-fail"},
						},
					},
					Offset: 0,
				},
			},
		},
	})
	var bulkDirectLeg *corev1.DispatchCommandEffect
	for _, eff := range bulkEffs {
		if d := eff.GetTransport().GetDispatchCommand(); d != nil {
			bulkDirectLeg = d
		}
	}
	if !bulkOK || bulkReqID == "" || bulkDirectLeg == nil || coord.PendingTicketCount() != basePending+1 {
		t.Fatalf("expected tracked direct bulk ticket, ok=%v req=%q leg=%v pending=%d base=%d", bulkOK, bulkReqID, bulkDirectLeg != nil, coord.PendingTicketCount(), basePending)
	}
	bulkFallbackRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:      bulkDirectLeg.RequestId,
				AttemptId:      bulkDirectLeg.AttemptId,
				Source:         corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT,
				NotForwarded:   true,
				RouteWasDirect: true,
				DirectTicketId: bulkDirectLeg.DirectTicketId,
				TransportCode:  "timeout",
			},
		}}},
	})
	var bulkRelayRpc *corev1.RelayRpcEffect
	for _, eff := range bulkFallbackRes.Effects {
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			bulkRelayRpc = r
		}
	}
	if bulkRelayRpc == nil {
		t.Fatalf("expected fallback relay FORWARD after direct bulk failure")
	}
	var bulkFwdReq v1.ForwardRequest
	_ = proto.Unmarshal(bulkRelayRpc.RequestBytes, &bulkFwdReq)
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          bulkRelayRpc.OpId,
				ResponseBytes: testrelay.MarshalForwardResp(bulkFwdReq.AttemptId, "rejected", "failed", h.sealCommandResult(bulkReqID, sid, "rejected", "failed")),
			},
		}}},
	})
	if coord.PendingTicketCount() != basePending {
		t.Fatalf("expected failed bulk transfer to release all tickets, pending=%d base=%d", coord.PendingTicketCount(), basePending)
	}

	h.step(&corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP}}}},
	})
	if coord.PendingTicketCount() != 0 {
		t.Fatalf("expected SYNC_LIFECYCLE_KIND_STOP to clear all tickets, pending=%d", coord.PendingTicketCount())
	}
}

func TestSyncDirectCreateSessionDualSendAndBulkSingleLeg(t *testing.T) {
	h := newDirectSyncHarness(t)
	sid := "sess-phase2-1"
	h.connectMainAndList(sid)
	h.driveDirectHandshake()

	// Ordinary side-effect command (CreateSession) must dual-send over DIRECT + RELAY with identical RequestID/Deadline.
	_, ok, effs := h.submitAndDrain(SubmitCommandParams{
		SlotKey:   "slot-create-1",
		MachineID: h.daemon.id,
		Command: &v1.Command{
			Kind: &v1.Command_CreateSession{
				CreateSession: &v1.CreateSessionRequest{Cwd: "/tmp/demo", Agent: v1.Agent_AGENT_CODEX},
			},
		},
	})
	if !ok {
		t.Fatal("expected CreateSession to dispatch")
	}
	var directEff *corev1.DispatchCommandEffect
	var relayRpc *corev1.RelayRpcEffect
	for _, eff := range effs {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil && dc.RouteLeg == corev1.CommandRouteLeg_COMMAND_ROUTE_LEG_DIRECT {
			directEff = dc
		}
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			relayRpc = r
		}
	}
	if directEff == nil || relayRpc == nil {
		t.Fatalf("expected CreateSession dual-send on both DIRECT and RELAY Forward, got direct=%v relay=%v", directEff, relayRpc)
	}
	var fwdReq v1.ForwardRequest
	if err := proto.Unmarshal(relayRpc.RequestBytes, &fwdReq); err != nil {
		t.Fatalf("unmarshal ForwardRequest: %v", err)
	}
	var directEnv v1.Envelope
	if err := proto.Unmarshal(directEff.RawSealedEnvelope, &directEnv); err != nil {
		t.Fatalf("unmarshal RawSealedEnvelope: %v", err)
	}
	if len(directEff.RawSealedEnvelope) == 0 || fwdReq.Command == nil || !bytes.Equal(directEnv.Ciphertext, fwdReq.Command.Ciphertext) {
		t.Fatalf("dual-send legs must carry identical SealedEnvelope bytes")
	}

	// Bulk chunk command (ReadBlobChunk) must stay single-leg (never dual-sent).
	_, ok, bulkEffs := h.submitAndDrain(SubmitCommandParams{
		SlotKey:     "slot-bulk-1",
		MachineID:   h.daemon.id,
		SessionID:   sid,
		BulkFileKey: sid + "/f-1",
		BulkBytes:   65536,
		Command: &v1.Command{
			Kind: &v1.Command_ReadBlobChunk{
				ReadBlobChunk: &v1.ReadBlobChunkRequest{
					Source: &v1.BlobReadSource{
						Source: &v1.BlobReadSource_SharedFile{
							SharedFile: &v1.SharedFileSource{SessionId: sid, FileId: "f-1"},
						},
					},
					Offset: 0,
				},
			},
		},
	})
	if !ok {
		t.Fatal("expected ReadBlobChunk to dispatch")
	}
	dispatchCount := 0
	for _, eff := range bulkEffs {
		if eff.GetTransport().GetDispatchCommand() != nil || (eff.GetTransport().GetRelayRpc() != nil && eff.GetTransport().GetRelayRpc().Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD) {
			dispatchCount++
		}
	}
	if dispatchCount != 1 {
		t.Fatalf("bulk chunk command must stay single-leg (not dual-sent), got %d legs", dispatchCount)
	}
}

func TestSyncDirectLegacyDaemonCreateSessionStaysRelayOnly(t *testing.T) {
	h := newDirectSyncHarness(t)
	h.legacyDaemon = true // Phase 1 daemon: advertises only Control 15, NOT Phase 2/3 controls
	sid := "sess-legacy-1"
	h.connectMainAndList(sid)
	h.driveDirectHandshake()

	// Against a legacy Phase 1 daemon, CreateSession MUST stay relay-only (never hitting path_unavailable on direct).
	_, ok, effs := h.submitAndDrain(SubmitCommandParams{
		SlotKey:   "slot-legacy-create",
		MachineID: h.daemon.id,
		Command: &v1.Command{
			Kind: &v1.Command_CreateSession{
				CreateSession: &v1.CreateSessionRequest{Cwd: "/tmp/legacy", Agent: v1.Agent_AGENT_CODEX},
			},
		},
	})
	if !ok {
		t.Fatal("expected CreateSession to dispatch on legacy daemon")
	}
	var directCount, relayCount int
	for _, eff := range effs {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil && dc.RouteLeg == corev1.CommandRouteLeg_COMMAND_ROUTE_LEG_DIRECT {
			directCount++
		}
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			relayCount++
		}
	}
	if directCount != 0 || relayCount != 1 {
		t.Fatalf("expected legacy daemon CreateSession relay-only (direct=0, relay=1), got direct=%d relay=%d", directCount, relayCount)
	}

	// Legacy Phase 1 interactive command (Send) STILL dual-sends without regressing Phase 1 behavior.
	_, ok, sendEffs := h.submitAndDrain(SubmitCommandParams{
		SlotKey:   "slot-legacy-send",
		MachineID: h.daemon.id,
		SessionID: sid,
		Command: &v1.Command{
			Kind: &v1.Command_Send{Send: &v1.SendRequest{SessionId: sid, Text: "hi"}},
		},
	})
	if !ok {
		t.Fatal("expected Send to dispatch on legacy daemon")
	}
	directCount, relayCount = 0, 0
	for _, eff := range sendEffs {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil && dc.RouteLeg == corev1.CommandRouteLeg_COMMAND_ROUTE_LEG_DIRECT {
			directCount++
		}
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			relayCount++
		}
	}
	if directCount != 1 || relayCount != 1 {
		t.Fatalf("expected legacy daemon Send to dual-send (direct=1, relay=1), got direct=%d relay=%d", directCount, relayCount)
	}
}

// TestSyncDirectTerminalConfirmationFlowM4 verifies M4 Core-driven confirmation UI wiring
// through the unified terminal byte-pipe effects (TerminalStateChangedEffect + TerminalConfirmRebuildAction).
func TestSyncDirectTerminalConfirmationFlowM4(t *testing.T) {
	h := newDirectSyncHarness(t)
	sid := "sess-m4-ui"
	h.connectMainAndList(sid)
	h.driveDirectHandshake()

	// Register an active terminal stream directly on the Engine so CoordTerminalState
	// transitions emit TerminalStateChangedEffect.
	streamID := "m4ui0123456789abcdef0123456789ab"
	h.eng.activeTerminals = map[string]*activeTerminal{
		streamID: {
			opID:             91,
			streamID:         streamID,
			sessionID:        sid,
			machineID:        h.daemon.id,
			initialLegID:     []byte("relay00000000099"),
			initialLegOpened: true,
			openConfirmed:    true,
		},
	}
	h.eng.Run(func(ctx *StepContext) {
		h.eng.emitCoordEffects(ctx, h.eng.ensureTransportCoord().TerminalDirectOpen(
			h.eng.nowMs, streamID, h.daemon.id, sid, []byte("relay00000000099"),
		))
		h.eng.emitCoordEffects(ctx, h.eng.ensureTransportCoord().TerminalDirectLeg(
			h.eng.nowMs, streamID, []byte("relay00000000099"), false, true, 0,
		))
	})

	// Emit CoordTerminalState(TermStateFailStop, NeedsConfirmation=true) -> CONFIRM_INPUT.
	res1 := h.eng.Run(func(ctx *StepContext) {
		h.eng.emitCoordEffects(ctx, []transport.CoordEffect{
			transport.CoordTerminalState{
				StreamID:          streamID,
				State:             transport.TermStateFailStop,
				Reason:            "stream_failed",
				NeedsConfirmation: true,
			},
		})
	})
	var gotInputConfirm *corev1.TerminalStateChangedEffect
	for _, eff := range res1.Effects {
		if st := eff.GetTransport().GetTerminalStateChanged(); st != nil {
			gotInputConfirm = st
		}
	}
	if gotInputConfirm == nil || gotInputConfirm.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CONFIRM_INPUT || gotInputConfirm.ReasonCode != "stream_failed" {
		t.Fatalf("expected input confirmation CONFIRM_INPUT/stream_failed, got %+v", gotInputConfirm)
	}

	// Emit CoordTerminalState(TermStateInstanceChange, NeedsConfirmation=true) -> CONFIRM_RESTART.
	res2 := h.eng.Run(func(ctx *StepContext) {
		h.eng.emitCoordEffects(ctx, []transport.CoordEffect{
			transport.CoordTerminalState{
				StreamID:          streamID,
				State:             transport.TermStateInstanceChange,
				Reason:            "daemon_unavailable",
				NeedsConfirmation: true,
			},
		})
	})
	var gotRestartConfirm *corev1.TerminalStateChangedEffect
	for _, eff := range res2.Effects {
		if st := eff.GetTransport().GetTerminalStateChanged(); st != nil {
			gotRestartConfirm = st
		}
	}
	if gotRestartConfirm == nil || gotRestartConfirm.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CONFIRM_RESTART || gotRestartConfirm.ReasonCode != "daemon_unavailable" {
		t.Fatalf("expected restart confirmation CONFIRM_RESTART/daemon_unavailable, got %+v", gotRestartConfirm)
	}

	// Dispatch TerminalConfirmRebuildAction -> emits TERMINAL_LIFECYCLE_STATE_REBUILD("rebuild_confirmed").
	res3 := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalConfirmRebuild{
			TerminalConfirmRebuild: &corev1.TerminalConfirmRebuildAction{StreamId: streamID},
		}}},
	})
	var gotRebuild *corev1.TerminalStateChangedEffect
	for _, eff := range res3.Effects {
		if st := eff.GetTransport().GetTerminalStateChanged(); st != nil {
			gotRebuild = st
		}
	}
	if gotRebuild == nil || gotRebuild.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_REBUILD || gotRebuild.ReasonCode != "rebuild_confirmed" {
		t.Fatalf("expected TERMINAL_LIFECYCLE_STATE_REBUILD(rebuild_confirmed), got %+v", gotRebuild)
	}
}

func TestSyncDirectTerminalReconnectingAndReconciledStateEffect(t *testing.T) {
	h := newDirectSyncHarness(t)
	sid := "sess-term-reconn"
	h.connectMainAndList(sid)
	h.driveDirectHandshake()

	streamID := "reconn0123456789abcdef0123456789"
	relayLeg := []byte("relay00000000101")
	h.eng.activeTerminals = map[string]*activeTerminal{
		streamID: {
			opID:             101,
			streamID:         streamID,
			sessionID:        sid,
			machineID:        h.daemon.id,
			initialLegID:     relayLeg,
			initialLegOpened: true,
			openConfirmed:    true,
		},
	}
	h.eng.Run(func(ctx *StepContext) {
		h.eng.emitCoordEffects(ctx, h.eng.ensureTransportCoord().TerminalDirectOpen(
			h.eng.nowMs, streamID, h.daemon.id, sid, relayLeg,
		))
		h.eng.emitCoordEffects(ctx, h.eng.ensureTransportCoord().TerminalDirectLeg(
			h.eng.nowMs, streamID, relayLeg, false, true, 0,
		))
	})

	// Drop relay leg while DirectPath stays open -> terminal stays live on DirectPath (no reconnecting state).
	dropRelay := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
			TerminalSocket: &corev1.TerminalSocketEvent{StreamId: streamID, LegId: relayLeg, Closed: true},
		}}},
	})
	for _, eff := range dropRelay.Effects {
		if st := eff.GetTransport().GetTerminalStateChanged(); st != nil {
			t.Fatalf("expected no TerminalStateChangedEffect while DirectPath leg remains open, got %+v", st)
		}
	}

	// Main relay disconnects and DirectPath round closes (e.g. network change / proof expiry) -> emits reconnecting immediately.
	dropBoth := h.step(&corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
			NetworkChanged: &corev1.NetworkChangedEvent{Available: false},
		}}},
	})
	var gotReconnecting *corev1.TerminalStateChangedEffect
	for _, eff := range dropBoth.Effects {
		if st := eff.GetTransport().GetTerminalStateChanged(); st != nil {
			gotReconnecting = st
		}
	}
	if gotReconnecting == nil || gotReconnecting.OpId != 101 || gotReconnecting.ReasonCode != "reconnecting" {
		t.Fatalf("expected immediate reconnecting TerminalStateChangedEffect when both legs drop, got %+v", gotReconnecting)
	}

	// Replacement relay leg opens -> emits reconciled so the shell restores live state without reopening tmux.
	replLeg := []byte("relay00000000102")
	reattach := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
			TerminalSocket: &corev1.TerminalSocketEvent{StreamId: streamID, LegId: replLeg, Opened: true},
		}}},
	})
	var gotReconciled *corev1.TerminalStateChangedEffect
	for _, eff := range reattach.Effects {
		if st := eff.GetTransport().GetTerminalStateChanged(); st != nil {
			gotReconciled = st
		}
	}
	if gotReconciled == nil || gotReconciled.OpId != 101 || gotReconciled.ReasonCode != "reconciled" {
		t.Fatalf("expected reconciled TerminalStateChangedEffect on leg recovery, got %+v", gotReconciled)
	}
}

func TestDirectEventsAppendImmediatelyWhenAnchoredBySnapshot(t *testing.T) {
	h := newDirectSyncHarness(t)
	const sid = "sess-anchored-direct"
	h.connectMainAndList(sid)
	h.driveDirectHandshake()

	buf := newEventBuffer(sid, v1.Agent_AGENT_CLAUDE, h.eng.monoMs)
	h.eng.buffers[sid] = buf
	buf.windowStartSeq = 701
	buf.events = make([]*v1.Event, 500)
	for i := 0; i < 500; i++ {
		seq := uint64(701 + i)
		buf.events[i] = &v1.Event{
			SessionId: sid,
			Seq:       seq,
			Kind:      &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "anchored"}},
		}
		buf.verifiedSeqs[seq] = true
	}
	if !buf.applyVerifiedSnapshot(&v1.SessionHistorySnapshot{ThroughSeq: 1000}, v1.Agent_AGENT_CLAUDE) {
		t.Fatal("expected applyVerifiedSnapshot(1000) to anchor buffer [701..1200]")
	}
	if buf.AnchorSeq() != 1000 || buf.WindowEndSeq() != 1200 {
		t.Fatalf("expected anchored window [701..1200], got anchor=%d end=%d", buf.AnchorSeq(), buf.WindowEndSeq())
	}

	ev1201 := h.sealDirectEvent(sid, 1201, h.daemon)
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectEventsReceived{
			DirectEventsReceived: &corev1.DirectEventsReceivedEvent{
				MachineId:    h.daemon.id,
				SessionId:    sid,
				PcId:         h.readPCID,
				RawEnvelopes: testrelay.MustRawSlice([]*v1.Envelope{ev1201}),
			},
		}}},
	})
	if buf.WindowStartSeq() != 701 || buf.WindowEndSeq() != 1201 || len(buf.ShownEvents()) != 501 {
		t.Fatalf("expected DirectEventsReceived to append seq=1201 immediately onto anchored [701..1200], got start=%d end=%d len=%d",
			buf.WindowStartSeq(), buf.WindowEndSeq(), len(buf.ShownEvents()))
	}
}

func TestSyncDirectStatelessBlobBulkRoutingAndRawEnvelopes(t *testing.T) {
	h := newDirectSyncHarness(t)
	const sid = "sess-stateless-blob"
	h.connectMainAndList(sid)
	h.driveDirectHandshake()

	// 1. WriteBlobChunk(IMAGE) and WriteBlobChunk(FILE) route over Direct bulkPCID
	// completely statelessly (without any prior BeginBlobWrite command), and seal with Compression == 0.
	paddedChunk := make([]byte, 65536)
	copy(paddedChunk, []byte("hello-blob"))

	for _, tc := range []struct {
		name string
		kind v1.BlobKind
		tid  string
	}{
		{name: "image", kind: v1.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, tid: "tr-img-stateless"},
		{name: "file", kind: v1.BlobKind_BLOB_KIND_ATTACHMENT_FILE, tid: "tr-file-stateless"},
	} {
		_, ok, effs := h.submitAndDrain(SubmitCommandParams{
			MachineID:   h.daemon.id,
			BulkFileKey: tc.tid,
			BulkBytes:   int64(len(paddedChunk)),
			BulkUpload:  true,
			Command: &v1.Command{
				Kind: &v1.Command_WriteBlobChunk{
					WriteBlobChunk: &v1.WriteBlobChunkRequest{
						TransferId: tc.tid,
						Kind:       tc.kind,
						Offset:     0,
						Data:       paddedChunk,
					},
				},
			},
		})
		if !ok {
			t.Fatalf("%s: expected WriteBlobChunk to dispatch", tc.name)
		}
		var dc *corev1.DispatchCommandEffect
		var relayFwd *corev1.RelayRpcEffect
		for _, eff := range effs {
			if d := eff.GetTransport().GetDispatchCommand(); d != nil {
				dc = d
			}
			if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
				relayFwd = r
			}
		}
		if dc == nil || relayFwd != nil {
			t.Fatalf("%s: expected single-leg Direct dispatch (no relay leg), got dc=%v relay=%v", tc.name, dc != nil, relayFwd != nil)
		}
		if dc.RouteLeg != corev1.CommandRouteLeg_COMMAND_ROUTE_LEG_DIRECT || dc.DirectPcId != h.bulkPCID {
			t.Fatalf("%s: expected Direct bulkPCID=%d, got leg=%v pcID=%d", tc.name, h.bulkPCID, dc.RouteLeg, dc.DirectPcId)
		}
		var env v1.Envelope
		if err := proto.Unmarshal(dc.RawSealedEnvelope, &env); err != nil {
			t.Fatalf("%s: unmarshal sealed envelope: %v", tc.name, err)
		}
		hdr, err := devicesec.ParseHeader(env.SecurityHeader)
		if err != nil {
			t.Fatalf("%s: parse security header: %v", tc.name, err)
		}
		if hdr.Compression != 0 {
			t.Fatalf("%s: expected uncompressed WriteBlobChunk envelope (Compression=0), got %d", tc.name, hdr.Compression)
		}
	}

	// 2. Non-padded chunk length (65535 != 65536) or BLOB_KIND_UNSPECIFIED does not use Direct bulkPCID.
	_, okBadLen, effsBadLen := h.submitAndDrain(SubmitCommandParams{
		MachineID: h.daemon.id,
		Command: &v1.Command{
			Kind: &v1.Command_WriteBlobChunk{
				WriteBlobChunk: &v1.WriteBlobChunkRequest{
					TransferId: "tr-bad-len",
					Kind:       v1.BlobKind_BLOB_KIND_ATTACHMENT_FILE,
					Offset:     0,
					Data:       paddedChunk[:65535],
				},
			},
		},
	})
	if !okBadLen {
		t.Fatal("expected mismatched-size WriteBlobChunk to dispatch via relay")
	}
	for _, eff := range effsBadLen {
		if d := eff.GetTransport().GetDispatchCommand(); d != nil && d.RouteLeg == corev1.CommandRouteLeg_COMMAND_ROUTE_LEG_DIRECT {
			t.Fatalf("mismatched chunk size must NOT route over Direct bulkPCID")
		}
	}

	// 3. ReadBlobChunk(shared_file) routes over Direct bulkPCID without BulkFileKey (deriving session_id/file_id from source),
	// accepts uncompressed (Compression=0) result envelopes, and rejects compressed (Compression=1) result envelopes.
	readReqID, okRead, effsRead := h.submitAndDrain(SubmitCommandParams{
		MachineID: h.daemon.id,
		SessionID: sid,
		BulkBytes: 65536,
		Command: &v1.Command{
			Kind: &v1.Command_ReadBlobChunk{
				ReadBlobChunk: &v1.ReadBlobChunkRequest{
					Source: &v1.BlobReadSource{
						Source: &v1.BlobReadSource_SharedFile{
							SharedFile: &v1.SharedFileSource{SessionId: sid, FileId: "f-raw"},
						},
					},
					Offset: 0,
				},
			},
		},
	})
	if !okRead {
		t.Fatal("expected ReadBlobChunk to dispatch")
	}
	var readDC *corev1.DispatchCommandEffect
	for _, eff := range effsRead {
		if d := eff.GetTransport().GetDispatchCommand(); d != nil {
			readDC = d
		}
	}
	if readDC == nil || readDC.RouteLeg != corev1.CommandRouteLeg_COMMAND_ROUTE_LEG_DIRECT || readDC.DirectPcId != h.bulkPCID {
		t.Fatalf("expected ReadBlobChunk over Direct bulkPCID=%d, got %+v", h.bulkPCID, readDC)
	}

	// Build an uncompressed (Compression=0) ReadBlobChunk result envelope from daemon and verify ObservedBytes & settlement.
	prep := h.eng.inFlightCmds[readReqID]
	s1, err := devicesec.ParseState(h.statesRaw[len(h.statesRaw)-1])
	if err != nil {
		t.Fatal(err)
	}
	sec := bytes.Repeat([]byte{0x22}, 32)
	actor := syncTestActor{
		id:   h.daemon.id,
		ed:   h.daemon.signPriv,
		edP:  h.daemon.signPub[:],
		x:    h.daemon.xPriv,
		xPub: h.daemon.xPub,
	}
	totalSz := uint64(10)
	resBody := &v1.CommandResult{
		Outcome:         "executed",
		Reason:          "executed",
		RequestKeyHash:  prep.RequestKeyHash,
		PayloadHash:     prep.PayloadHash,
		ResultAvailable: true,
		Kind: &v1.CommandResult_ReadBlobChunk{
			ReadBlobChunk: &v1.ReadBlobChunkResponse{
				Data:       paddedChunk,
				TotalBytes: &totalSz,
			},
		},
	}
	rawResEnv := sealWireObj(t, actor, h.domain, s1, sec, nil, mustMarshal(resBody), devicesec.Result, h.daemon.id, sid, readReqID, 0)
	settledStep := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:       readReqID,
				AttemptId:       readDC.AttemptId,
				Source:          corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
				RouteWasDirect:  true,
				DirectTicketId:  readDC.DirectTicketId,
				AttemptBound:    true,
				RawSealedResult: mustMarshal(rawResEnv),
			},
		}}},
	})
	if len(settledStep.Settled) != 1 || settledStep.Settled[0].Category != outcome.Executed || !settledStep.Settled[0].RouteWasDirect {
		t.Fatalf("expected uncompressed ReadBlobChunk result to settle Executed over Direct, got %+v", settledStep.Settled)
	}

	// Also verify devicesec.ValidateAndDecodeBody rejects a compressed (Compression=1) ReadBlobChunk result
	// and a compressed (Compression=1) WriteBlobChunk command (using RFC 1951 stored deflate block framing).
	storedDeflate := func(raw []byte) []byte {
		n := uint16(len(raw))
		nn := ^n
		out := []byte{0x01, byte(n), byte(n >> 8), byte(nn), byte(nn >> 8)}
		return append(out, raw...)
	}
	sh, _ := s1.Hash()
	badResHdr := devicesec.Header{
		Account: s1.Core.Account, Domain: h.domain, Epoch: s1.Core.Epoch, State: sh,
		ContentEpoch: s1.Core.ContentEpoch, Sender: h.daemon.id, Kind: devicesec.Result.Kind(),
		Purpose: devicesec.Result, Compression: 1, Machine: h.daemon.id, Session: sid, Request: "req-compressed",
	}
	smallReadRes := mustMarshal(&v1.CommandResult{
		Kind: &v1.CommandResult_ReadBlobChunk{ReadBlobChunk: &v1.ReadBlobChunkResponse{Data: []byte{0}}},
	})
	if _, _, err := devicesec.ValidateAndDecodeBody(badResHdr, storedDeflate(smallReadRes)); err == nil {
		t.Fatal("expected ReadBlobChunk result with Compression=1 to be rejected")
	}
	badCmdHdr := devicesec.Header{
		Account: s1.Core.Account, Domain: h.domain, Epoch: s1.Core.Epoch, State: sh,
		ContentEpoch: s1.Core.ContentEpoch, Sender: h.client.id, Kind: devicesec.Command.Kind(),
		Purpose: devicesec.Command, Compression: 1, Machine: h.daemon.id, Request: "req-cmd-compressed",
	}
	smallWriteCmd := mustMarshal(&v1.Command{
		ProtocolVersion: PeerVersion,
		Kind: &v1.Command_WriteBlobChunk{
			WriteBlobChunk: &v1.WriteBlobChunkRequest{
				TransferId: "tr-1",
				Kind:       v1.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE,
				Data:       []byte{0},
			},
		},
	})
	if _, _, err := devicesec.ValidateAndDecodeBody(badCmdHdr, storedDeflate(smallWriteCmd)); err == nil {
		t.Fatal("expected WriteBlobChunk command with Compression=1 to be rejected")
	}
}
