package deviceauth

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

func TestEndpointCacheInvalidationOnHeadAndLeaseChange(t *testing.T) {
	c := newCurrentChain(t)
	path := filepath.Join(t.TempDir(), "machine.db")
	ep := c.machineEndpoint(t, path)
	defer ep.Close()

	now := uint64(time.Now().UnixMilli())
	_, head1, _ := ep.Snapshot()
	h1, err := head1.Hash()
	if err != nil {
		t.Fatal(err)
	}
	if err := ep.CheckLease(now); err != nil {
		t.Fatalf("CheckLease head1: %v", err)
	}
	if err := ep.CheckPeer(c.machine, c.client, h1, now); err != nil {
		t.Fatalf("CheckPeer head1: %v", err)
	}
	if ep.LeaseExpiration() == 0 {
		t.Fatal("expected non-zero LeaseExpiration for head1")
	}

	// Warm purpose key cache via Prepare.
	seed := bytes.Repeat([]byte{0x11}, 32)
	termHdr := devicesec.Header{
		Kind:    uint32(devicesec.TerminalOutput.Kind()),
		Purpose: devicesec.TerminalOutput,
		Machine: c.machine.ID,
		Session: "sess-cache",
		Request: "stream-0123456789abcdef",
		Seq:     1,
	}
	outPlain1, err := proto.Marshal(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Output{Output: []byte("hello")}})
	if err != nil {
		t.Fatal(err)
	}
	outPlain2, err := proto.Marshal(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Output{Output: []byte("hello2")}})
	if err != nil {
		t.Fatal(err)
	}
	w1, err := ep.Prepare(termHdr, seed, outPlain1)
	if err != nil {
		t.Fatalf("Prepare head1: %v", err)
	}
	ep.mu.Lock()
	pkCount := len(ep.cachedPurposeKeys)
	ep.mu.Unlock()
	if pkCount == 0 {
		t.Fatal("expected cachedPurposeKeys to be populated after Prepare")
	}

	// Install a new head WITHOUT a lease: old lease must be invalidated immediately
	// and cachedPurposeKeys must be cleared.
	oldSecret, err := ep.ContentSecret(head1.Core.ContentEpoch)
	if err != nil {
		t.Fatal(err)
	}
	secretNext := bytes.Repeat([]byte{0x99}, 32)
	extra, _, _ := testMember(t, 0x77, devicesec.Client)
	members := append([]devicesec.Member{}, head1.Core.Members...)
	members = append(members, extra)
	head2, err := testBuildMembershipState(head1, members, nil, oldSecret, secretNext, c.phoneEd, now+500)
	if err != nil {
		t.Fatalf("BuildMembershipState: %v", err)
	}
	h2, err := head2.Hash()
	if err != nil {
		t.Fatal(err)
	}
	if err := ep.Install([]devicesec.State{head2}, []*devicesec.RecoveryStatement{nil}); err != nil {
		t.Fatalf("Install head2: %v", err)
	}
	if err := ep.CheckLease(now + 600); !errors.Is(err, devicesec.ErrStale) {
		t.Fatalf("CheckLease after head advance without lease: got %v, want ErrStale", err)
	}
	if err := ep.CheckPeer(c.machine, c.client, h1, now+600); !errors.Is(err, devicesec.ErrUntrusted) {
		t.Fatalf("CheckPeer with old head: got %v, want ErrUntrusted", err)
	}
	if err := ep.CheckPeer(c.machine, c.client, h2, now+600); !errors.Is(err, devicesec.ErrStale) {
		t.Fatalf("CheckPeer with new head before lease: got %v, want ErrStale", err)
	}
	if got := ep.LeaseExpiration(); got != 0 {
		t.Fatalf("LeaseExpiration after head advance without lease: got %d, want 0", got)
	}
	ep.mu.Lock()
	if len(ep.cachedPurposeKeys) != 0 {
		ep.mu.Unlock()
		t.Fatal("cachedPurposeKeys not cleared after head install")
	}
	ep.mu.Unlock()

	// Now install lease for head2: CheckLease, CheckPeer(h2), and LeaseExpiration recover.
	lease2, err := testBuildLease(head2, c.phoneEd, now+600)
	if err != nil {
		t.Fatalf("BuildLease head2: %v", err)
	}
	if err := ep.InstallLease(lease2, now+600); err != nil {
		t.Fatalf("InstallLease head2: %v", err)
	}
	if err := ep.CheckLease(now + 700); err != nil {
		t.Fatalf("CheckLease head2: %v", err)
	}
	if err := ep.CheckPeer(c.machine, c.client, h2, now+700); err != nil {
		t.Fatalf("CheckPeer head2: %v", err)
	}
	if got := ep.LeaseExpiration(); got != lease2.NotAfter {
		t.Fatalf("LeaseExpiration head2: got %d, want %d", got, lease2.NotAfter)
	}
	// Historical envelope from head1 still opens cleanly, and new Prepare uses head2.
	if _, _, err := ep.Open(w1, seed, false, now+700); err != nil {
		t.Fatalf("Open historical head1 envelope: %v", err)
	}
	termHdr.Seq = 2
	w2, err := ep.Prepare(termHdr, seed, outPlain2)
	if err != nil {
		t.Fatalf("Prepare head2: %v", err)
	}
	gotHdr, gotPlain, err := ep.Open(w2, seed, true, now+700)
	if err != nil || gotHdr.Epoch != head2.Core.Epoch || gotHdr.ContentEpoch != head2.Core.ContentEpoch || !bytes.Equal(gotPlain, outPlain2) {
		t.Fatalf("Open head2: hdr=%+v plain=%q err=%v", gotHdr, gotPlain, err)
	}
}

func TestCloseZeroesPrivateAndContentKeys(t *testing.T) {
	c := newCurrentChain(t)
	ep := c.machineEndpoint(t, "")

	// Warm cachedPurposeKeys via Prepare.
	seed := bytes.Repeat([]byte{0x22}, 32)
	_, err := ep.Prepare(devicesec.Header{
		Kind:    uint32(devicesec.TerminalOutput.Kind()),
		Purpose: devicesec.TerminalOutput,
		Machine: c.machine.ID,
		Session: "sess-zero",
		Request: "stream-0123456789abcdef",
		Seq:     1,
	}, seed, []byte("payload"))
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	ep.mu.Lock()
	edSeed := ep.data.EdSeed
	xPriv := ep.data.XPrivate
	secret := ep.data.Secret
	edPriv := ep.cachedEdPriv
	var contentSlices [][]byte
	for _, ck := range ep.data.ContentKeys {
		contentSlices = append(contentSlices, ck)
	}
	var purposeSlices [][]byte
	for _, pk := range ep.cachedPurposeKeys {
		purposeSlices = append(purposeSlices, pk)
	}
	ep.mu.Unlock()

	if allZero(edSeed) || allZero(xPriv) || allZero(secret) || allZero(edPriv) || len(contentSlices) == 0 || len(purposeSlices) == 0 {
		t.Fatal("expected non-zero key slices before Close")
	}

	if err := ep.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	for name, s := range map[string][]byte{
		"EdSeed":       edSeed,
		"XPrivate":     xPriv,
		"Secret":       secret,
		"cachedEdPriv": edPriv,
	} {
		if !allZero(s) {
			t.Fatalf("%s was not zeroed on Close", name)
		}
	}
	for i, s := range contentSlices {
		if !allZero(s) {
			t.Fatalf("ContentKeys[%d] was not zeroed on Close", i)
		}
	}
	for i, s := range purposeSlices {
		if !allZero(s) {
			t.Fatalf("cachedPurposeKeys[%d] was not zeroed on Close", i)
		}
	}
}

func TestHotPathNotBlockedByPersistMu(t *testing.T) {
	c := newCurrentChain(t)
	path := filepath.Join(t.TempDir(), "machine.db")
	machine := c.machineEndpoint(t, path)
	defer machine.Close()
	client := c.clientEndpoint(t)
	defer client.Close()

	now := uint64(time.Now().UnixMilli())
	_, head, _ := machine.Snapshot()
	headHash, err := head.Hash()
	if err != nil {
		t.Fatal(err)
	}
	seed := bytes.Repeat([]byte{0x33}, 32)
	termPlain, err := proto.Marshal(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Input{Input: []byte("ls\n")}})
	if err != nil {
		t.Fatal(err)
	}
	termWire, err := client.Prepare(devicesec.Header{
		Kind:     uint32(devicesec.TerminalInput.Kind()),
		Purpose:  devicesec.TerminalInput,
		Machine:  c.machine.ID,
		Session:  "sess-1",
		Request:  "stream-0123456789abcdef",
		Seq:      1,
		Deadline: now + 60_000,
	}, seed, termPlain)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate an in-flight SQLite fsync holding persistMu.
	machine.persistMu.Lock()
	done := make(chan error, 1)
	go func() {
		if err := machine.CheckLease(now); err != nil {
			done <- err
			return
		}
		if err := machine.CheckPeer(c.machine, c.client, headHash, now); err != nil {
			done <- err
			return
		}
		outPlain, _ := proto.Marshal(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Output{Output: []byte("output")}})
		outWire, err := machine.Prepare(devicesec.Header{
			Kind:    uint32(devicesec.TerminalOutput.Kind()),
			Purpose: devicesec.TerminalOutput,
			Machine: c.machine.ID,
			Session: "sess-1",
			Request: "stream-0123456789abcdef",
			Seq:     1,
		}, seed, outPlain)
		if err != nil {
			done <- err
			return
		}
		if _, _, err := machine.Open(outWire, seed, true, now); err != nil {
			done <- err
			return
		}
		auth, err := machine.Authenticate(termWire, seed, now)
		if err != nil {
			done <- err
			return
		}
		if _, err := machine.AcceptAuthenticated(context.Background(), auth, now, AcceptOptions{}, func(devicesec.Header, []byte) (Completion, error) {
			return Final(nil), nil
		}); err != nil {
			done <- err
			return
		}
		done <- nil
	}()

	select {
	case err := <-done:
		machine.persistMu.Unlock()
		if err != nil {
			t.Fatalf("hot-path op failed while persistMu held: %v", err)
		}
	case <-time.After(2 * time.Second):
		machine.persistMu.Unlock()
		t.Fatal("hot-path operations stalled while persistMu was held")
	}
}

func TestConcurrentPersistentCommandsAndTerminalFramesRace(t *testing.T) {
	c := newCurrentChain(t)
	path := filepath.Join(t.TempDir(), "machine.db")
	machine := c.machineEndpoint(t, path)
	defer machine.Close()
	client := c.clientEndpoint(t)
	defer client.Close()

	now := uint64(time.Now().UnixMilli())
	seed := bytes.Repeat([]byte{0x44}, 32)
	cmdPlain := commandBody(t)
	termPlain, err := proto.Marshal(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Input{Input: []byte("a")}})
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 64)

	// Persistent commands
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			reqID := "concurrent-cmd-000000" + string(rune('a'+idx))
			w, err := client.Prepare(devicesec.Header{
				Kind:     uint32(devicesec.Command.Kind()),
				Purpose:  devicesec.Command,
				Machine:  c.machine.ID,
				Request:  reqID,
				Deadline: now + 60_000,
			}, nil, cmdPlain)
			if err != nil {
				errCh <- err
				return
			}
			res, err := machine.AcceptWith(context.Background(), w, nil, now, AcceptOptions{}, func(devicesec.Header, []byte) (Completion, error) {
				return Final([]byte("ok")), nil
			})
			if err != nil || string(res) != "ok" {
				errCh <- errors.New("persistent command failed: " + string(res))
				return
			}
		}(i)
	}

	// Concurrent volatile terminal inputs + Prepare/Open/CheckLease
	for i := range 16 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			w, err := client.Prepare(devicesec.Header{
				Kind:     uint32(devicesec.TerminalInput.Kind()),
				Purpose:  devicesec.TerminalInput,
				Machine:  c.machine.ID,
				Session:  "sess-race",
				Request:  "stream-0123456789abcdef",
				Seq:      uint64(idx + 1),
				Deadline: now + 60_000,
			}, seed, termPlain)
			if err != nil {
				errCh <- err
				return
			}
			auth, err := machine.Authenticate(w, seed, now)
			if err != nil {
				errCh <- err
				return
			}
			if _, err := machine.AcceptAuthenticated(context.Background(), auth, now, AcceptOptions{}, func(devicesec.Header, []byte) (Completion, error) {
				return Final(nil), nil
			}); err != nil {
				errCh <- err
				return
			}
			if err := machine.CheckLease(now); err != nil {
				errCh <- err
				return
			}
		}(i)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

func BenchmarkCheckLease(b *testing.B) {
	c := newCurrentChain(&testing.T{})
	ep := c.machineEndpoint(&testing.T{}, "")
	defer ep.Close()
	now := uint64(time.Now().UnixMilli())
	b.ReportAllocs()
	for b.Loop() {
		if err := ep.CheckLease(now); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCheckPeer(b *testing.B) {
	c := newCurrentChain(&testing.T{})
	ep := c.machineEndpoint(&testing.T{}, "")
	defer ep.Close()
	now := uint64(time.Now().UnixMilli())
	_, head, _ := ep.Snapshot()
	h, _ := head.Hash()
	b.ReportAllocs()
	for b.Loop() {
		if err := ep.CheckPeer(c.machine, c.client, h, now); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPrepareAndOpenTerminal(b *testing.B) {
	c := newCurrentChain(&testing.T{})
	machine := c.machineEndpoint(&testing.T{}, "")
	defer machine.Close()
	client := c.clientEndpoint(&testing.T{})
	defer client.Close()
	now := uint64(time.Now().UnixMilli())
	seed := bytes.Repeat([]byte{0x55}, 32)
	plain, _ := proto.Marshal(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Input{Input: []byte("echo hello\n")}})
	hdr := devicesec.Header{
		Kind:     uint32(devicesec.TerminalInput.Kind()),
		Purpose:  devicesec.TerminalInput,
		Machine:  c.machine.ID,
		Session:  "sess-bench",
		Request:  "stream-0123456789abcdef",
		Seq:      1,
		Deadline: now + 60_000,
	}
	b.ReportAllocs()
	for b.Loop() {
		hdr.Seq++
		w, err := client.Prepare(hdr, seed, plain)
		if err != nil {
			b.Fatal(err)
		}
		if _, _, err := machine.Open(w, seed, true, now); err != nil {
			b.Fatal(err)
		}
	}
}

func TestHotPathNotBlockedByTouchOrInstallLease(t *testing.T) {
	c := newCurrentChain(t)
	path := filepath.Join(t.TempDir(), "machine.db")
	machine := c.machineEndpoint(t, path)
	defer machine.Close()
	machine.floorFlushC = make(chan time.Time)

	now := uint64(time.Now().UnixMilli())
	pin, head, cachedHash, id := machine.SnapshotWithHash()
	wantHash, err := head.Hash()
	if err != nil {
		t.Fatal(err)
	}
	if cachedHash != wantHash || id != c.machine.ID || pin.Account == "" {
		t.Fatalf("SnapshotWithHash mismatch: hash=%x want=%x id=%q", cachedHash, wantHash, id)
	}
	gotHash, ok := machine.HeadHash()
	if !ok || gotHash != wantHash {
		t.Fatalf("HeadHash = (%x, %v), want (%x, true)", gotHash, ok, wantHash)
	}

	// 1. Touch holds only floorWriteMu (not e.mu) during SQLite persistence.
	machine.floorWriteMu.Lock()
	touchDone := make(chan error, 1)
	go func() {
		touchDone <- machine.Touch(now + floorWriteInterval + 500)
	}()

	hotPathCheck := func(label string) {
		t.Helper()
		done := make(chan error, 1)
		go func() {
			if _, ok := machine.HeadHash(); !ok {
				done <- errors.New("HeadHash false")
				return
			}
			if _, _, _, _ = machine.SnapshotWithHash(); false {
				return
			}
			if err := machine.CheckPeer(c.machine, c.client, wantHash, now); err != nil {
				done <- err
				return
			}
			outPlain, _ := proto.Marshal(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Output{Output: []byte("ok")}})
			_, err := machine.Prepare(devicesec.Header{
				Kind:    uint32(devicesec.TerminalOutput.Kind()),
				Purpose: devicesec.TerminalOutput,
				Machine: c.machine.ID,
				Session: "sess-touch",
				Request: "stream-0123456789abcdef",
				Seq:     1,
			}, bytes.Repeat([]byte{0x66}, 32), outPlain)
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s: hot path failed: %v", label, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: hot path blocked while disk write was stalled", label)
		}
	}

	hotPathCheck("during Touch")
	machine.floorWriteMu.Unlock()
	if err := <-touchDone; err != nil {
		t.Fatalf("Touch failed: %v", err)
	}

	// 2. InstallLease holds only persistMu (not e.mu) during SQLite persistence.
	newLease, err := testBuildLease(head, c.phoneEd, now+floorWriteInterval+1000)
	if err != nil {
		t.Fatal(err)
	}
	machine.persistMu.Lock()
	leaseDone := make(chan error, 1)
	go func() {
		leaseDone <- machine.InstallLease(newLease, now+floorWriteInterval+1000)
	}()
	hotPathCheck("during InstallLease")
	machine.persistMu.Unlock()
	if err := <-leaseDone; err != nil {
		t.Fatalf("InstallLease failed: %v", err)
	}
	if got := machine.LeaseExpiration(); got != newLease.NotAfter {
		t.Fatalf("LeaseExpiration = %d, want %d", got, newLease.NotAfter)
	}
}

func BenchmarkHeadHash(b *testing.B) {
	c := newCurrentChain(&testing.T{})
	ep := c.machineEndpoint(&testing.T{}, "")
	defer ep.Close()
	b.ReportAllocs()
	for b.Loop() {
		if _, ok := ep.HeadHash(); !ok {
			b.Fatal("missing head hash")
		}
	}
}
