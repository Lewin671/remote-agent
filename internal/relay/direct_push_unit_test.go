package relay

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/internal/protocol"
	"github.com/Lewin671/remote-agent/internal/transport"
	"github.com/Lewin671/remote-agent/internal/transport/direct"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/peerwire"
	"google.golang.org/protobuf/proto"
)

func TestDirectPeerQueueLimitsAndFreshnessRevocationGate(t *testing.T) {
	t.Setenv("REMOTE_AGENT_HOME", t.TempDir())
	c := &conn{}
	keys := initializeTestSecurityKeys(t, c)
	var nowMs atomic.Uint64
	nowMs.Store(uint64(time.Now().UnixMilli()))
	c.security.clock = nowMs.Load

	pin, head, selfID := c.security.endpoint.Snapshot()
	hash, err := head.Hash()
	if err != nil {
		t.Fatal(err)
	}
	c.security.directFresh.Store(&directFreshness{
		head:       hash,
		until:      nowMs.Load() + 20_000,
		leaseUntil: c.security.endpoint.LeaseExpiration(),
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	link := transport.NewLink(ctx)
	defer link.Close()
	c.acct.Security = &SecurityConfig{XPrivate: keys.x, MLKemSeed: keys.mlkemSeed}
	c.r = &Relay{directLoopback: true}
	ep := &endpoint{r: c.r, acct: c.acct, security: c.security, lifetime: link.Context(), link: link}
	ep.admissionOwner()
	defer ep.admission.close()

	d := &dispatcher{ctx: ctx, cancel: cancel, link: link, endpoint: ep, security: c.security, acct: c.acct}
	m, err := newDirectManager(d)
	if err != nil {
		t.Fatal(err)
	}
	defer m.close()

	self, _ := head.Core.Member(selfID)
	peerMem, _ := head.Core.Member(head.Core.AuthorityID)
	boxPub, _ := ecdh.X25519().NewPublicKey(peerMem.XPublic[:])
	psk, err := c.security.endpoint.PeerPSK()
	if err != nil {
		t.Fatal(err)
	}
	codec, _ := peerwire.NewCodec(pin.Account, pin.Domain, hash, head.Core.Epoch, protocol.PeerVersion, psk)
	sess, err := direct.NewSession(ctx, direct.SessionConfig{
		Self:       m.self,
		Peer:       peerwire.Public{ID: []byte(peerMem.ID), Role: 1, Sign: peerMem.EdPublic[:], Box: boxPub.Bytes()},
		Codec:      codec,
		Connection: make([]byte, 16),
		Deadline:   nowMs.Load() + 10_000,
		Pool:       direct.NewPool(4),
		Allow:      func() bool { return true },
		Send:       func(direct.Outbound) bool { return true },
		Now:        func() time.Time { return time.UnixMilli(int64(nowMs.Load())) },
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	dp := &directPeer{
		policyVersion: m.policy.version(peerMem.ID),
		binding:       deviceauth.PeerBinding{Self: self, Peer: peerMem, Head: hash},
		codec:         codec,
		session:       sess,
		writeWake:     make(chan struct{}, 1),
	}
	dp.processValid.Store(true)

	// 1. Low queue drops oversize (> MaxSingleFragmentBytes) and > 32 items without blocking high queue.
	if dp.enqueueLow(make([]byte, direct.MaxSingleFragmentBytes+1)) {
		t.Fatal("expected enqueueLow to reject oversize payload")
	}
	small := make([]byte, 128)
	for i := range directEventQueueMaxItems {
		if !dp.enqueueLow(small) {
			t.Fatalf("expected enqueueLow #%d to succeed", i)
		}
	}
	if dp.enqueueLow(small) {
		t.Fatal("expected enqueueLow #33 to drop when queue full")
	}
	if !dp.enqueueHigh([]byte("result"), time.Now().Add(time.Second)) {
		t.Fatal("high-priority CommandResult must succeed even when lowQueue is full")
	}
	// Verify popWrite strictly prioritizes highQueue before lowQueue.
	if item, isHigh, ok := dp.popWrite(); !ok || !isHigh || string(item.raw) != "result" {
		t.Fatalf("expected highQueue item first, got ok=%v isHigh=%v raw=%q", ok, isHigh, item.raw)
	}
	if _, isHigh, ok := dp.popWrite(); !ok || isHigh {
		t.Fatalf("expected lowQueue item after highQueue drained, got ok=%v isHigh=%v", ok, isHigh)
	}

	// 2. Freshness expiry immediately disables peerAuthorized / peerAllowed.
	if !m.peerAuthorized(dp) {
		t.Fatal("expected peerAuthorized true before freshness expiry")
	}
	nowMs.Add(25_000) // past 20s directFresh window
	if m.peerAuthorized(dp) {
		t.Fatal("expected peerAuthorized false after freshness expiry")
	}

	// 3. Renew freshness, then add and revoke a real non-authority client via deviceauth.Install.
	c.security.directFresh.Store(&directFreshness{
		head:       hash,
		until:      nowMs.Load() + 20_000,
		leaseUntil: c.security.endpoint.LeaseExpiration(),
	})
	if !m.peerAuthorized(dp) {
		t.Fatal("expected peerAuthorized true after freshness renewal")
	}

	_, c2Ed, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, c2XPub, err := deviceauth.NewXKey()
	if err != nil {
		t.Fatal(err)
	}
	_, c2MLKemPub, err := deviceauth.NewMLKEM768Key()
	if err != nil {
		t.Fatal(err)
	}
	c2, err := devicesec.NewMemberPQ(c2Ed.Public().(ed25519.PublicKey), c2XPub, c2MLKemPub, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	keys.mlkemPubs[c2.ID] = c2MLKemPub
	secret3 := make([]byte, 32)
	secret3[0] = 3
	addedState, err := deviceauth.BuildPairStatePQ(head, c2, keys.mlkemPubs, keys.secret, secret3, keys.phone, keys.phoneMLDSASeed, nowMs.Load()+1)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.security.endpoint.Install([]devicesec.State{addedState}, []*devicesec.RecoveryStatement{nil}); err != nil {
		t.Fatal(err)
	}
	addedLease, err := deviceauth.BuildLeasePQ(addedState, keys.phone, keys.phoneMLDSASeed, addedState.Core.IssuedAt)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.security.endpoint.InstallLease(addedLease, nowMs.Load()); err != nil {
		t.Fatal(err)
	}
	addedHash, _ := addedState.Hash()
	addedPSK, err := c.security.endpoint.PeerPSK()
	if err != nil {
		t.Fatal(err)
	}
	addedCodec, err := peerwire.NewCodec(pin.Account, pin.Domain, addedHash, addedState.Core.Epoch, protocol.PeerVersion, addedPSK)
	if err != nil {
		t.Fatal(err)
	}
	c.security.directFresh.Store(&directFreshness{
		head:       addedHash,
		until:      nowMs.Load() + 20_000,
		leaseUntil: c.security.endpoint.LeaseExpiration(),
	})
	sess2, err := direct.NewSession(ctx, direct.SessionConfig{
		Self:       m.self,
		Peer:       peerwire.Public{ID: []byte(c2.ID), Role: 1, Sign: c2.EdPublic[:], Box: c2BoxPub(t, c2XPub).Bytes()},
		Codec:      addedCodec,
		Connection: make([]byte, 16),
		Deadline:   nowMs.Load() + 10_000,
		Pool:       direct.NewPool(4),
		Allow:      func() bool { return true },
		Send:       func(direct.Outbound) bool { return true },
		Now:        func() time.Time { return time.UnixMilli(int64(nowMs.Load())) },
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess2.Close()
	addedSelf, _ := addedState.Core.Member(selfID)
	dp2 := &directPeer{
		policyVersion: m.policy.version(c2.ID),
		binding:       deviceauth.PeerBinding{Self: addedSelf, Peer: c2, Head: addedHash},
		codec:         addedCodec,
		session:       sess2,
		writeWake:     make(chan struct{}, 1),
	}
	dp2.processValid.Store(true)
	if !m.peerAuthorized(dp2) {
		t.Fatalf("expected added client dp2 authorized before revocation: allowed=%v directCurrent=%v checkPeer=%v active=%v now=%d lease=%d",
			m.peerAllowed(dp2), m.d.security.directCurrent(dp2.binding.Self, dp2.binding.Peer, dp2.binding.Head),
			m.d.security.endpoint.CheckPeer(dp2.binding.Self, dp2.binding.Peer, dp2.binding.Head, m.d.security.now()),
			sess2.Active(), m.d.security.now(), c.security.endpoint.LeaseExpiration())
	}
	revokedState, err := deviceauth.BuildMembershipStatePQ(addedState, head.Core.Members, []string{c2.ID}, keys.mlkemPubs, secret3, keys.secret, keys.phone, keys.phoneMLDSASeed, nowMs.Load()+2)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.security.endpoint.Install([]devicesec.State{revokedState}, []*devicesec.RecoveryStatement{nil}); err != nil {
		t.Fatal(err)
	}
	revokedLease, err := deviceauth.BuildLeasePQ(revokedState, keys.phone, keys.phoneMLDSASeed, revokedState.Core.IssuedAt)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.security.endpoint.InstallLease(revokedLease, nowMs.Load()); err != nil {
		t.Fatal(err)
	}
	revokedHash, _ := revokedState.Hash()
	c.security.directFresh.Store(&directFreshness{
		head:       revokedHash,
		until:      nowMs.Load() + 20_000,
		leaseUntil: c.security.endpoint.LeaseExpiration(),
	})
	if m.peerAuthorized(dp2) {
		t.Fatal("expected peerAuthorized false after member revocation via Install")
	}

	// 4. Low queue also enforces the 256 KiB total byte cap even with < 32 items.
	dp.writeMu.Lock()
	dp.lowQueue = nil
	dp.lowBytes = 0
	dp.writeMu.Unlock()
	chunk := make([]byte, direct.MaxSingleFragmentBytes) // ~16 KiB; 17 items would exceed 256 KiB
	accepted := 0
	for range 20 {
		if dp.enqueueLow(chunk) {
			accepted++
		}
	}
	if accepted == 0 || accepted >= 20 {
		t.Fatalf("expected byte cap to bound queued items, got accepted=%d", accepted)
	}

	// 5. Missing key in non-nil initialAfter map calls startTail with hasInitial=false (after=0) in reconcileTailersLocked.
	type tailStartCall struct {
		after      uint64
		hasInitial bool
	}
	var callsMu sync.Mutex
	calls := map[string]tailStartCall{}
	done := make(chan struct{}, 2)
	m.mu.Lock()
	m.startTail = func(_ context.Context, sid string, after uint64, hasInitial bool) {
		callsMu.Lock()
		calls[sid] = tailStartCall{after: after, hasInitial: hasInitial}
		callsMu.Unlock()
		done <- struct{}{}
	}
	// Step 2 moved the clock past sess's round deadline, so its ticker ends
	// it at some nondeterministic point; reconcile needs an active session.
	dp.session = sess2
	dp.paths[0] = new(direct.Path)
	dp.subscribed = map[string]struct{}{"present": {}, "missing": {}}
	m.active[peerMem.ID] = dp
	m.reconcileTailersLocked(map[string]uint64{"present": 42})
	m.mu.Unlock()
	for range 2 {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for reconcileTailersLocked starters")
		}
	}
	m.mu.Lock()
	delete(m.active, peerMem.ID)
	dp.paths[0] = nil
	dp.subscribed = nil
	m.reconcileTailersLocked(nil)
	m.mu.Unlock()
	callsMu.Lock()
	defer callsMu.Unlock()
	if got := calls["present"]; !got.hasInitial || got.after != 42 {
		t.Fatalf("expected present key call={42, true}, got %+v", got)
	}
	if got := calls["missing"]; got.hasInitial || got.after != 0 {
		t.Fatalf("expected missing key call={0, false}, got %+v", got)
	}
}

func c2BoxPub(t *testing.T, raw []byte) *ecdh.PublicKey {
	t.Helper()
	k, err := ecdh.X25519().NewPublicKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

type countingImageBackend struct {
	Backend
	mu     sync.Mutex
	states map[string]ImageUpload
	calls  map[string]int
}

func (b *countingImageBackend) Image(_ string, imageID string) ImageUpload {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls[imageID]++
	return b.states[imageID]
}

func TestPushDirectEventDeduplicatesBackendImageLookups(t *testing.T) {
	t.Setenv("REMOTE_AGENT_HOME", t.TempDir())
	c := &conn{}
	keys := initializeTestSecurityKeys(t, c)
	nowMs := uint64(time.Now().UnixMilli())
	c.security.clock = func() uint64 { return nowMs }

	pin, head, hash, selfID := c.security.endpoint.SnapshotWithHash()
	c.security.directFresh.Store(&directFreshness{
		head:       hash,
		until:      nowMs + 20_000,
		leaseUntil: c.security.endpoint.LeaseExpiration(),
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	link := transport.NewLink(ctx)
	defer link.Close()
	c.acct.Security = &SecurityConfig{XPrivate: keys.x, MLKemSeed: keys.mlkemSeed}
	c.r = &Relay{directLoopback: true}
	ep := &endpoint{r: c.r, acct: c.acct, security: c.security, lifetime: link.Context(), link: link}
	d := &dispatcher{ctx: ctx, cancel: cancel, link: link, endpoint: ep, security: c.security, acct: c.acct}
	m, err := newDirectManager(d)
	if err != nil {
		t.Fatal(err)
	}
	defer m.close()

	self, _ := head.Core.Member(selfID)
	peerMem, _ := head.Core.Member(head.Core.AuthorityID)
	boxPub, _ := ecdh.X25519().NewPublicKey(peerMem.XPublic[:])
	psk, err := c.security.endpoint.PeerPSK()
	if err != nil {
		t.Fatal(err)
	}
	codec, err := peerwire.NewCodec(pin.Account, pin.Domain, hash, head.Core.Epoch, protocol.PeerVersion, psk)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := direct.NewSession(ctx, direct.SessionConfig{
		Self:       m.self,
		Peer:       peerwire.Public{ID: []byte(peerMem.ID), Role: 1, Sign: peerMem.EdPublic[:], Box: boxPub.Bytes()},
		Codec:      codec,
		Connection: make([]byte, 16),
		Deadline:   nowMs + 10_000,
		Pool:       direct.NewPool(4),
		Allow:      func() bool { return true },
		Send:       func(direct.Outbound) bool { return true },
		Now:        func() time.Time { return time.UnixMilli(int64(nowMs)) },
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	dp := &directPeer{
		policyVersion: m.policy.version(peerMem.ID),
		binding:       deviceauth.PeerBinding{Self: self, Peer: peerMem, Head: hash},
		codec:         codec,
		session:       sess,
		subscribed:    map[string]struct{}{"sid-1": {}},
		writeWake:     make(chan struct{}, 1),
	}
	dp.paths[0] = new(direct.Path)
	dp.processValid.Store(true)

	m.mu.Lock()
	m.active[peerMem.ID] = dp
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.active, peerMem.ID)
		m.mu.Unlock()
	}()

	backend := &countingImageBackend{
		states: map[string]ImageUpload{
			"img-done":    {Done: true},
			"img-failed":  {Failed: true},
			"img-pending": {},
		},
		calls: map[string]int{},
	}
	sessionKey := make([]byte, 32)

	// Event with 2 unique synced images (plus a duplicate synced ref and a preview-only ref).
	ev := &pb.Event{
		SessionId: "sid-1",
		Seq:       1,
		Kind: &pb.Event_UserMessage{UserMessage: &pb.UserMessage{
			Text: "check images",
			Images: []*pb.ImageRef{
				{ImageId: "img-done", Sync: pb.ImageSync_IMAGE_SYNC_SYNCED, DisplayWidth: 100, DisplayHeight: 100},
				{ImageId: "img-failed", Sync: pb.ImageSync_IMAGE_SYNC_SYNCED, DisplayWidth: 100, DisplayHeight: 100, Preview: []byte("thumb")},
				{ImageId: "img-done", Sync: pb.ImageSync_IMAGE_SYNC_SYNCED, DisplayWidth: 100, DisplayHeight: 100},
				{ImageId: "img-preview", Sync: pb.ImageSync_IMAGE_SYNC_PREVIEW_ONLY, Preview: []byte("p")},
			},
		}},
	}
	m.pushDirectEvent(ctx, sessionKey, "sid-1", ev, backend)

	if backend.calls["img-done"] != 1 || backend.calls["img-failed"] != 1 || backend.calls["img-preview"] != 0 {
		t.Fatalf("unexpected backend.Image call counts: %v (want img-done=1, img-failed=1, img-preview=0)", backend.calls)
	}
	item, isHigh, ok := dp.popWrite()
	if !ok || isHigh {
		t.Fatalf("expected enqueued low-priority event, got ok=%v isHigh=%v", ok, isHigh)
	}
	env := &pb.Envelope{}
	if err := proto.Unmarshal(item.raw, env); err != nil {
		t.Fatalf("unmarshal pushed envelope: %v", err)
	}
	wire, err := deviceauth.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope: %v", err)
	}
	h, plain, err := c.security.endpoint.Open(wire, sessionKey, true, nowMs)
	if err != nil {
		t.Fatalf("Open pushed event: %v", err)
	}
	plain, err = deviceauth.Unpack(h, plain)
	if err != nil {
		t.Fatalf("Unpack pushed event: %v", err)
	}
	gotEv := &pb.Event{}
	if err := proto.Unmarshal(plain, gotEv); err != nil {
		t.Fatalf("unmarshal pushed event: %v", err)
	}
	gotImgs := gotEv.GetUserMessage().GetImages()
	if len(gotImgs) != 4 || gotImgs[0].Sync != pb.ImageSync_IMAGE_SYNC_SYNCED || gotImgs[1].Sync != pb.ImageSync_IMAGE_SYNC_PREVIEW_ONLY || gotImgs[2].Sync != pb.ImageSync_IMAGE_SYNC_SYNCED {
		t.Fatalf("unexpected synced states after push: %+v", gotImgs)
	}

	// Event with an in-flight (not Done, not Failed) image must abort without enqueuing.
	pendingEv := &pb.Event{
		Seq: 2,
		Kind: &pb.Event_UserMessage{UserMessage: &pb.UserMessage{
			Images: []*pb.ImageRef{{ImageId: "img-pending", Sync: pb.ImageSync_IMAGE_SYNC_SYNCED}},
		}},
	}
	m.pushDirectEvent(ctx, sessionKey, "sid-1", pendingEv, backend)
	if backend.calls["img-pending"] != 1 {
		t.Fatalf("expected 1 lookup for img-pending, got %d", backend.calls["img-pending"])
	}
	if _, _, ok := dp.popWrite(); ok {
		t.Fatalf("expected pending image event not to be enqueued")
	}
}
