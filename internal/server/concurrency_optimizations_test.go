package server

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/shared/peerwire"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestSecurityHeadCacheAndReadPoolProceedDuringWrite(t *testing.T) {
	ts := newTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cp, cid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup")
	if err != nil {
		t.Fatal(err)
	}
	token := ts.login(t, cp, cid)
	dev, err := ts.srv.authenticate(ctx, token)
	if err != nil {
		t.Fatal(err)
	}

	// Clear the cache so the first authorizeDevice is a guaranteed cache miss.
	ts.srv.store.invalidateSecurityHead(dev.account)

	// Hold the single SQLite writer open in an active write transaction.
	tx, err := ts.srv.store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE accounts SET last_active_ms = last_active_ms WHERE id = ?`, dev.account); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	// Cache miss must load through the read pool without contending on db, and
	// read-only helpers (registration, device, account, securityStates) must
	// also succeed while db is busy.
	if err := ts.srv.authorizeDevice(ctx, dev, remoteagentv1connect.ClientServiceListMachinesProcedure); err != nil {
		tx.Rollback()
		t.Fatalf("authorizeDevice on cache miss blocked/failed during write: %v", err)
	}
	if _, err := ts.tenant().registration(ctx, cid); err != nil {
		tx.Rollback()
		t.Fatalf("registration blocked/failed during write: %v", err)
	}
	if _, err := ts.srv.store.device(ctx, cid); err != nil {
		tx.Rollback()
		t.Fatalf("device lookup blocked/failed during write: %v", err)
	}
	if _, err := ts.srv.store.account(ctx, dev.account); err != nil {
		tx.Rollback()
		t.Fatalf("account lookup blocked/failed during write: %v", err)
	}
	if _, _, err := ts.tenant().securityStates(ctx, 0, maxSecurityStates); err != nil {
		tx.Rollback()
		t.Fatalf("securityStates blocked/failed during write: %v", err)
	}

	// Now hold ALL read-pool connections too. A cached authorizeDevice must
	// still succeed with zero SQLite I/O.
	var held []*sql.Conn
	for range ts.srv.store.reader.Stats().MaxOpenConnections {
		c, err := ts.srv.store.reader.Conn(ctx)
		if err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		held = append(held, c)
	}
	if err := ts.srv.authorizeDevice(ctx, dev, remoteagentv1connect.ClientServiceListMachinesProcedure); err != nil {
		for _, c := range held {
			c.Close()
		}
		tx.Rollback()
		t.Fatalf("cached authorizeDevice hit SQLite: %v", err)
	}
	for _, c := range held {
		c.Close()
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}

	// Removing the device via PutSecurityState must invalidate the cache so
	// authorizeDevice immediately refuses the removed member.
	if err := ts.removeViaState(t, cid); err != nil {
		t.Fatal(err)
	}
	if err := ts.srv.authorizeDevice(ctx, dev, remoteagentv1connect.ClientServiceListMachinesProcedure); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("removed device stayed authorized in cache: %v", err)
	}
}

func TestPreliminaryAuthDeduplicatesTokenLookup(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	cp, cid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup")
	if err != nil {
		t.Fatal(err)
	}
	token := ts.login(t, cp, cid)
	dev, epoch, err := ts.srv.preliminaryRPCAccount(ctx, token)
	if err != nil || dev == nil {
		t.Fatalf("preliminaryRPCAccount: dev=%v err=%v", dev, err)
	}

	// Hold every reader connection so any DB lookup would block/timeout.
	var held []*sql.Conn
	for range ts.srv.store.reader.Stats().MaxOpenConnections {
		c, err := ts.srv.store.reader.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()

	cachedCtx := context.WithValue(ctx, preliminaryAuthKey{}, preliminaryAuth{
		token:     token,
		dev:       dev,
		authEpoch: epoch,
		at:        time.Now(),
	})
	shortCtx, cancel := context.WithTimeout(cachedCtx, 100*time.Millisecond)
	defer cancel()
	got, err := ts.srv.authenticateRPC(shortCtx, token)
	if err != nil || got.id != cid {
		t.Fatalf("authenticateRPC did not reuse preliminaryAuth: got=%v err=%v", got, err)
	}

	// Bumping authEpoch must force a DB re-check (which times out while reader
	// connections are held).
	ts.srv.store.bumpAuthEpoch()
	shortCtx2, cancel2 := context.WithTimeout(cachedCtx, 50*time.Millisecond)
	defer cancel2()
	if _, err := ts.srv.authenticateRPC(shortCtx2, token); err == nil {
		t.Fatal("authenticateRPC reused cached device after authEpoch bump")
	}

	// Stale preliminaryAuth (> preliminaryAuthMaxAge) must also re-check DB.
	staleCtx := context.WithValue(ctx, preliminaryAuthKey{}, preliminaryAuth{
		token:     token,
		dev:       dev,
		authEpoch: ts.srv.store.authEpoch.Load(),
		at:        time.Now().Add(-preliminaryAuthMaxAge - time.Millisecond),
	})
	shortCtx3, cancel3 := context.WithTimeout(staleCtx, 50*time.Millisecond)
	defer cancel3()
	if _, err := ts.srv.authenticateRPC(shortCtx3, token); err == nil {
		t.Fatal("authenticateRPC reused stale preliminaryAuth")
	}
}

func TestBeginStreamConcurrentWithRevokeStreams(t *testing.T) {
	t.Run("deterministic revocation window", func(t *testing.T) {
		ts := newTestServer(t)
		ctx := context.Background()
		cp, cid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup")
		if err != nil {
			t.Fatal(err)
		}
		token := ts.login(t, cp, cid)

		authDone := make(chan struct{})
		resume := make(chan struct{})
		var once sync.Once
		ts.srv.testAfterStreamAuth = func() {
			once.Do(func() {
				close(authDone)
				<-resume
			})
		}

		resErr := make(chan error, 1)
		go func() {
			_, _, release, err := ts.srv.beginStream(ctx, token)
			if release != nil {
				release()
			}
			resErr <- err
		}()

		<-authDone
		// Revoke the device completely while beginStream sits between auth and streamMu.Lock().
		if err := ts.removeViaState(t, cid); err != nil {
			t.Fatal(err)
		}
		close(resume)

		if err := <-resErr; err == nil {
			t.Fatal("beginStream registered a stream after revocation completed")
		}
		ts.srv.streamMu.Lock()
		leaked := len(ts.srv.streams[cid])
		ts.srv.streamMu.Unlock()
		if leaked != 0 {
			t.Fatalf("leaked %d revoked stream entries", leaked)
		}
	})

	t.Run("streamMu not held during SQLite I/O", func(t *testing.T) {
		ts := newTestServer(t)
		ctx := context.Background()
		cp, cid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup")
		if err != nil {
			t.Fatal(err)
		}
		token := ts.login(t, cp, cid)

		var held []*sql.Conn
		for range ts.srv.store.reader.Stats().MaxOpenConnections {
			c, err := ts.srv.store.reader.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			held = append(held, c)
		}
		released := false
		releaseConns := func() {
			if released {
				return
			}
			released = true
			for _, c := range held {
				c.Close()
			}
		}
		defer releaseConns()

		entered := make(chan struct{})
		release := make(chan struct{})
		var enterOnce, releaseOnce sync.Once
		releaseLookup := func() { releaseOnce.Do(func() { close(release) }) }
		defer releaseLookup()
		ts.srv.store.testBeforeTokenQuery = func(qctx context.Context) {
			enterOnce.Do(func() { close(entered) })
			select {
			case <-release:
			case <-qctx.Done():
			}
		}
		t.Cleanup(func() { ts.srv.store.testBeforeTokenQuery = nil })

		bctx, bcancel := context.WithCancel(ctx)
		defer bcancel()
		done := make(chan error, 1)
		go func() {
			_, _, rel, err := ts.srv.beginStream(bctx, token)
			if rel != nil {
				rel()
			}
			done <- err
		}()

		// Deterministically wait until beginStream is inside store.tokenDevice
		// (blocked before SQLite QueryRowContext), then verify streamMu is free.
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("beginStream did not enter tokenDevice")
		}
		lockDone := make(chan struct{})
		go func() {
			_ = ts.srv.streamDevices()
			ts.srv.revokeStreams("unrelated-device")
			close(lockDone)
		}()
		select {
		case <-lockDone:
		case <-time.After(time.Second):
			t.Fatal("streamMu was blocked while beginStream waited on SQLite")
		}
		bcancel()
		releaseLookup()
		releaseConns()
		<-done
	})

	t.Run("concurrent stress race", func(t *testing.T) {
		for round := range 8 {
			ts := newTestServer(t)
			ctx := context.Background()
			cp, cid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup")
			if err != nil {
				t.Fatal(err)
			}
			token := ts.login(t, cp, cid)

			type activeStream struct {
				ctx     context.Context
				release context.CancelFunc
			}
			var mu sync.Mutex
			var opened []activeStream
			var wg sync.WaitGroup
			start := make(chan struct{})
			for range 12 {
				wg.Go(func() {
					<-start
					sctx, _, rel, err := ts.srv.beginStream(ctx, token)
					if err != nil {
						return
					}
					mu.Lock()
					opened = append(opened, activeStream{ctx: sctx, release: rel})
					mu.Unlock()
				})
			}
			close(start)
			if err := ts.removeViaState(t, cid); err != nil {
				t.Fatalf("round %d: removeViaState: %v", round, err)
			}
			wg.Wait()
			// Every stream that was admitted before revocation must already have
			// its context canceled; none may remain alive after revocation returned.
			for i, st := range opened {
				if st.ctx.Err() == nil {
					st.release()
					t.Fatalf("round %d stream %d remained alive after revocation completed", round, i)
				}
				st.release()
			}
			ts.srv.streamMu.Lock()
			rem := len(ts.srv.streams[cid])
			total := ts.srv.totalStreams
			ts.srv.streamMu.Unlock()
			if rem != 0 || total != 0 {
				t.Fatalf("round %d: remaining=%d total=%d", round, rem, total)
			}
		}
	})
}

func TestExpiryStructuresO1Behavior(t *testing.T) {
	t.Run("attemptLedger two-stage heap", func(t *testing.T) {
		wall, mono := int64(1_000_000), int64(0)
		l := newAttemptLedger()
		l.clock = func() (int64, int64) { return wall, mono }

		// Insert entries with varied (out-of-order) deadlines.
		deadlines := []int64{wall + 90_000, wall + 10_000, wall + 50_000, wall + 30_000}
		for i, d := range deadlines {
			id := fmt.Sprintf("%032x", i+1)
			if _, err := l.reserve("acct", "dev", id, l.epoch, d, [32]byte{byte(i + 1)}); err != nil {
				t.Fatal(err)
			}
		}
		if len(l.entries) != 4 || len(l.monoHeap) != 4 || len(l.wallHeap) != 0 {
			t.Fatalf("initial: entries=%d mono=%d wall=%d", len(l.entries), len(l.monoHeap), len(l.wallHeap))
		}

		// Advance mono past the first two deadlines while keeping wall behind:
		// entries must move to wallHeap without being evicted.
		mono = 40_000 + resultQueryGrace + attemptGrace
		if _, err := l.reserve("acct", "dev", fmt.Sprintf("%032x", 10), l.epoch, wall+100_000, [32]byte{10}); err != nil {
			t.Fatal(err)
		}
		if len(l.entries) != 5 || len(l.wallHeap) != 2 {
			t.Fatalf("mono-only advance: entries=%d mono=%d wall=%d", len(l.entries), len(l.monoHeap), len(l.wallHeap))
		}

		// Now advance wall past deadline +10s only: exactly 1 entry evicted from wallHeap.
		wall = 1_000_000 + 20_000 + resultQueryGrace + attemptGrace
		if _, err := l.reserve("acct", "dev", fmt.Sprintf("%032x", 11), l.epoch, wall+100_000, [32]byte{11}); err != nil {
			t.Fatal(err)
		}
		if len(l.entries) != 5 || len(l.wallHeap) != 1 {
			t.Fatalf("partial wall advance: entries=%d mono=%d wall=%d", len(l.entries), len(l.monoHeap), len(l.wallHeap))
		}

		// Advance both clocks past all prior entries.
		wall += 500_000 + resultQueryGrace + attemptGrace
		mono += 500_000 + resultQueryGrace + attemptGrace
		if _, err := l.reserve("acct", "dev", fmt.Sprintf("%032x", 12), l.epoch, wall+1000, [32]byte{12}); err != nil {
			t.Fatal(err)
		}
		if len(l.entries) != 1 || len(l.monoHeap) != 1 || len(l.wallHeap) != 0 || l.accounts["acct"] != 1 {
			t.Fatalf("full advance: entries=%d mono=%d wall=%d acct=%d", len(l.entries), len(l.monoHeap), len(l.wallHeap), l.accounts["acct"])
		}
	})

	t.Run("challenges FIFO and per-account cleanup", func(t *testing.T) {
		ts := newTestServer(t)
		s := ts.srv
		s.cfg.MaxAccounts = 4

		// Taking challenges leaves zero dangling nodes or index entries.
		for i := range 20 {
			ch, err := s.newChallenge("dev-a", "acct-a")
			if err != nil {
				t.Fatalf("iter %d: %v", i, err)
			}
			if !s.takeChallenge("dev-a", ch) {
				t.Fatalf("iter %d: takeChallenge failed", i)
			}
		}
		s.challengeMu.Lock()
		if len(s.challenges) != 0 || len(s.challengeNodes) != 0 || s.challengeHead != nil || s.challengeTail != nil || len(s.deviceChallenges) != 0 || len(s.accountChallenges) != 0 {
			s.challengeMu.Unlock()
			t.Fatal("challenge structures leaked after takeChallenge")
		}
		s.challengeMu.Unlock()

		// clearAccountChallenges removes only the target account's challenges.
		for range 5 {
			if _, err := s.newChallenge("dev-a", "acct-a"); err != nil {
				t.Fatal(err)
			}
			if _, err := s.newChallenge("dev-b", "acct-b"); err != nil {
				t.Fatal(err)
			}
		}
		s.clearAccountChallenges("acct-a")
		if got := s.pendingChallenges(); got != 5 {
			t.Fatalf("pending after clearAccountChallenges = %d, want 5", got)
		}
		s.challengeMu.Lock()
		if len(s.accountChallenges["acct-a"]) != 0 || len(s.deviceChallenges["dev-a"]) != 0 {
			s.challengeMu.Unlock()
			t.Fatal("cleared account still present in index maps")
		}
		// Expire remaining challenges and verify sweep removes them in O(1) amortized.
		for k, c := range s.challenges {
			c.expires = time.Now().Add(-time.Second)
			s.challenges[k] = c
		}
		s.challengeMu.Unlock()

		if _, err := s.newChallenge("dev-c", "acct-c"); err != nil {
			t.Fatal(err)
		}
		if got := s.pendingChallenges(); got != 1 {
			t.Fatalf("pending after expiry sweep = %d, want 1", got)
		}
	})

	t.Run("pusher dual-TTL queues", func(t *testing.T) {
		ts := newTestServer(t)
		p := ts.srv.push
		st := ts.srv.store.tenant("acct")
		if err := p.notify(context.Background(), st, "s1", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, ""); err != nil {
			t.Fatal(err)
		}
		if err := p.notify(context.Background(), st, "s1", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, "dedupe-1"); err != nil {
			t.Fatal(err)
		}
		p.mu.Lock()
		if len(p.regular.recent) != 2 || p.regular.recentByAccount["acct"] != 2 {
			p.mu.Unlock()
			t.Fatalf("unexpected counts: recent=%d byAcct=%d", len(p.regular.recent), p.regular.recentByAccount["acct"])
		}
		// Expire only the coalesce entry (20s old < 1h dedupe TTL).
		for k, r := range p.regular.recent {
			r.at = time.Now().Add(-pushCoalesce - time.Second)
			p.regular.recent[k] = r
		}
		p.regular.sweepRecentLocked(time.Now())
		if len(p.regular.recent) != 1 || p.regular.recentByAccount["acct"] != 1 || p.regular.coalesceQueue.head != nil || p.regular.dedupeQueue.head == nil {
			p.mu.Unlock()
			t.Fatalf("dual-TTL sweep failed: recent=%d byAcct=%d", len(p.regular.recent), p.regular.recentByAccount["acct"])
		}
		p.mu.Unlock()
	})
}

func TestHubPerAccountChangeLockStaticHeartbeatAndDirectedParser(t *testing.T) {
	t.Run("static heartbeat frame", func(t *testing.T) {
		f := &pb.ServerFrame{}
		if err := proto.Unmarshal(heartbeatFrame.data, f); err != nil {
			t.Fatal(err)
		}
		if f.GetHeartbeat() == nil || heartbeatFrame.size != int64(len(heartbeatFrame.data)) {
			t.Fatalf("unexpected static heartbeat frame: %v size=%d", f, heartbeatFrame.size)
		}
	})

	t.Run("per-account keyLocker does not block other accounts", func(t *testing.T) {
		var kl keyLocker
		unlockA := kl.lock("acct-a")
		bAcquired := make(chan struct{})
		go func() {
			unlockB := kl.lock("acct-b")
			close(bAcquired)
			unlockB()
		}()
		select {
		case <-bAcquired:
		case <-time.After(time.Second):
			t.Fatal("acct-b blocked on acct-a lock")
		}
		unlockA()
		kl.mu.Lock()
		remaining := len(kl.locks)
		kl.mu.Unlock()
		if remaining != 0 {
			t.Fatalf("keyLocker leaked %d entries", remaining)
		}
	})

	t.Run("parseCanonicalDirectedPeerFrame matches peerwire", func(t *testing.T) {
		validFrame := &pb.DirectedPeerFrame{
			ToDevice:   []byte("0123456789abcdef0123456789abcdef"),
			FrameClass: pb.FrameClass_SIGNAL,
			FrameId:    []byte("0123456789abcdef"),
			Sealed:     []byte("sealed-payload"),
		}
		validWire, _ := proto.Marshal(&pb.PeerFrame{Kind: &pb.PeerFrame_DirectedPeerFrame{DirectedPeerFrame: validFrame}})
		emptyInnerWire := []byte{3<<3 | 2, 0}

		// Out-of-order inner fields (field 3 before field 1).
		var outOfOrderInner []byte
		outOfOrderInner = protowire.AppendTag(outOfOrderInner, 3, protowire.BytesType)
		outOfOrderInner = protowire.AppendBytes(outOfOrderInner, []byte("0123456789abcdef"))
		outOfOrderInner = protowire.AppendTag(outOfOrderInner, 1, protowire.BytesType)
		outOfOrderInner = protowire.AppendBytes(outOfOrderInner, []byte("0123456789abcdef0123456789abcdef"))
		var outOfOrderOuter []byte
		outOfOrderOuter = protowire.AppendTag(outOfOrderOuter, 3, protowire.BytesType)
		outOfOrderOuter = protowire.AppendBytes(outOfOrderOuter, outOfOrderInner)

		// Invalid enum value 3 (> e2 limit).
		var badEnumInner []byte
		badEnumInner = protowire.AppendTag(badEnumInner, 2, protowire.VarintType)
		badEnumInner = protowire.AppendVarint(badEnumInner, 3)
		var badEnumOuter []byte
		badEnumOuter = protowire.AppendTag(badEnumOuter, 3, protowire.BytesType)
		badEnumOuter = protowire.AppendBytes(badEnumOuter, badEnumInner)

		// Non-minimal varint length (0x80, 0x00 instead of 0x00).
		nonMinimalOuter := []byte{3<<3 | 2, 0x80, 0x00}

		// Unknown inner field 5.
		var unknownInner []byte
		unknownInner = protowire.AppendTag(unknownInner, 5, protowire.VarintType)
		unknownInner = protowire.AppendVarint(unknownInner, 1)
		var unknownOuter []byte
		unknownOuter = protowire.AppendTag(unknownOuter, 3, protowire.BytesType)
		unknownOuter = protowire.AppendBytes(unknownOuter, unknownInner)

		// Extra outer field alongside field 3.
		var extraOuter []byte
		extraOuter = append(extraOuter, validWire...)
		extraOuter = protowire.AppendTag(extraOuter, 2, protowire.BytesType)
		extraOuter = protowire.AppendBytes(extraOuter, nil)

		cases := []struct {
			name string
			raw  []byte
		}{
			{"valid", validWire},
			{"empty-inner", emptyInnerWire},
			{"out-of-order", outOfOrderOuter},
			{"bad-enum", badEnumOuter},
			{"non-minimal", nonMinimalOuter},
			{"unknown-inner", unknownOuter},
			{"extra-outer", extraOuter},
			{"oversize", make([]byte, 65537)},
			{"truncated", validWire[:len(validWire)-2]},
		}
		for _, tc := range cases {
			refOK := false
			if outer, err := peerwire.Parse(tc.raw, 1); err == nil && len(outer) == 1 && outer[3].Bytes {
				if _, err := peerwire.NormalizeMessage(outer[3].B, "DirectedPeerFrame"); err == nil {
					refOK = true
				}
			}
			got, gotOK := parseCanonicalDirectedPeerFrame(tc.raw)
			if gotOK != refOK {
				t.Errorf("%s: parseCanonicalDirectedPeerFrame ok=%v, peerwire ref ok=%v", tc.name, gotOK, refOK)
			}
			if gotOK && tc.name == "valid" && !proto.Equal(got, validFrame) {
				t.Errorf("parsed DirectedPeerFrame mismatch: got %v want %v", got, validFrame)
			}
		}
	})
}

func TestCorruptStoredEnvelopeSurfacesError(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	a := ts.account(t, ts.keys)
	acct := ts.acct()
	st := ts.srv.store.tenant(acct)
	// Invalid protobuf wire format (tag 0 / unmatched group wire type).
	corrupt := []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}

	// Corrupt events row -> GetEvents returns CodeInternal instead of nil envelope.
	if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT INTO sessions(account_id,session_id,machine_id,key,updated_ms) VALUES(?,?,?,?,1)`, acct, "s-corrupt-ev", a.mid, testEnvBytes("k")); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT INTO events(account_id,session_id,seq,envelope) VALUES(?,?,1,?)`, acct, "s-corrupt-ev", corrupt); err != nil {
		t.Fatal(err)
	}
	if _, err := a.client.GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{SessionId: "s-corrupt-ev"})); connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("corrupt event row: got %v, want internal error", err)
	}
	if _, _, _, err := st.eventsBefore(ctx, "s-corrupt-ev", 0, 2, 10); err == nil {
		t.Fatal("eventsBefore swallowed corrupt event row")
	}

	// Corrupt snapshot row -> sessionSnapshot returns error.
	if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT INTO session_snapshots(account_id,session_id,seq,envelope) VALUES(?,?,1,?)`, acct, "s-corrupt-ev", corrupt); err != nil {
		t.Fatal(err)
	}
	if _, err := st.sessionSnapshot(ctx, "s-corrupt-ev"); err == nil {
		t.Fatal("sessionSnapshot swallowed corrupt snapshot row")
	}

	// Corrupt image row -> GetImage returns CodeInternal.
	imgID := "0123456789abcdef0123456789abcdef"
	if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT INTO images(account_id,session_id,image_id,machine_id,envelope,bytes,created_ms,expires_ms) VALUES(?,?,?,?,?,?,1,?)`,
		acct, "s-corrupt-ev", imgID, a.mid, corrupt, len(corrupt), nowMs()+time.Hour.Milliseconds()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.client.GetImage(ctx, connect.NewRequest(&pb.GetImageRequest{SessionId: "s-corrupt-ev", ImageId: imgID})); connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("corrupt image row: got %v, want internal error", err)
	}

	// Corrupt session key row -> sessionsByID / liveSessions returns error.
	if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT INTO sessions(account_id,session_id,machine_id,key,updated_ms) VALUES(?,?,?,?,1)`, acct, "s-corrupt-key", a.mid, corrupt); err != nil {
		t.Fatal(err)
	}
	if _, err := st.sessionsByID(ctx, []string{"s-corrupt-key"}, &sessionBudget{}); err == nil {
		t.Fatal("sessionsByID swallowed corrupt session key")
	}
	if _, err := st.liveSessions(ctx, &sessionBudget{}); err == nil {
		t.Fatal("liveSessions swallowed corrupt session key")
	}

	// Corrupt machine metadata -> ListMachines returns CodeInternal.
	if _, err := ts.srv.store.db.ExecContext(ctx, `UPDATE machines SET meta = ? WHERE account_id = ? AND id = ?`, corrupt, acct, a.mid); err != nil {
		t.Fatal(err)
	}
	if _, err := a.client.ListMachines(ctx, connect.NewRequest(&pb.ListMachinesRequest{})); connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("corrupt machine meta: got %v, want internal error", err)
	}

	// Corrupt device metadata -> ListDevices returns CodeInternal.
	if _, err := ts.srv.store.db.ExecContext(ctx, `UPDATE devices SET meta = ? WHERE account_id = ? AND id = ?`, corrupt, acct, a.cid); err != nil {
		t.Fatal(err)
	}
	if _, err := a.client.ListDevices(ctx, connect.NewRequest(&pb.ListDevicesRequest{})); connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("corrupt device meta: got %v, want internal error", err)
	}

	// Corrupt account prefs -> GetAccountPrefs returns CodeInternal.
	if _, err := ts.srv.store.db.ExecContext(ctx, `INSERT INTO account_prefs(account_id,object_id,revision,envelope,updated_ms) VALUES(?,'corrupt-prefs',1,?,1)`, acct, corrupt); err != nil {
		t.Fatal(err)
	}
	if _, err := a.client.GetAccountPrefs(ctx, connect.NewRequest(&pb.GetAccountPrefsRequest{ObjectId: "corrupt-prefs"})); connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("corrupt account prefs: got %v, want internal error", err)
	}
	if _, err := unmarshalEnv(corrupt); err == nil {
		t.Fatal("unmarshalEnv swallowed corrupt protobuf bytes")
	}
}
