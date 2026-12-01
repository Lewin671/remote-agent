package deviceauth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAuthenticatedCapabilityKeepsOriginalBytesAndOwner(t *testing.T) {
	c := newCurrentChain(t)
	e := c.machineEndpoint(t, "")
	defer e.Close()
	other := c.machineEndpoint(t, "")
	defer other.Close()
	client := c.clientEndpoint(t)
	defer client.Close()
	// Repeated known protobuf fields are valid but would be collapsed by
	// decoding and reserializing. The wire authorization binds all these bytes.
	original := bytes.Repeat(commandBody(t), 512)
	now := uint64(time.Now().UnixMilli())
	wire, err := client.Prepare(devicesec.Header{Purpose: devicesec.Command, Kind: 5, Machine: c.machine.ID, Request: "authenticated-byte-identity", Deadline: now + 60000}, nil, original)
	if err != nil {
		t.Fatal(err)
	}
	a, err := e.Authenticate(wire, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	copy := a.Body()
	copy[0] ^= 1
	if !bytes.Equal(a.Body(), original) {
		t.Fatal("caller mutated authenticated bytes")
	}
	calls := 0
	fn := func(h devicesec.Header, plain []byte) (Completion, error) {
		calls++
		decoded, err := Unpack(h, plain)
		if err != nil || !bytes.Equal(decoded, original) {
			t.Error("original protobuf bytes changed")
		}
		return Final([]byte("done")), nil
	}
	if _, err := other.AcceptAuthenticated(context.Background(), a, now, AcceptOptions{}, fn); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatal("capability crossed endpoint ownership")
	}
	if calls != 0 {
		t.Fatal("foreign endpoint executed capability")
	}
	if _, err := e.AcceptAuthenticated(context.Background(), a, now, AcceptOptions{}, fn); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("callbacks=%d", calls)
	}
}
func TestAbandonedCallbackCannotPublishLateFinalResult(t *testing.T) {
	c := newCurrentChain(t)
	e := c.machineEndpoint(t, "")
	defer e.Close()
	client := c.clientEndpoint(t)
	defer client.Close()
	now := uint64(time.Now().UnixMilli())
	wire, err := client.Prepare(devicesec.Header{Purpose: devicesec.Command, Kind: 5, Machine: c.machine.ID, Request: "overdue-mutation-identity", Deadline: now + 60000}, nil, commandBody(t))
	if err != nil {
		t.Fatal(err)
	}
	a, err := e.Authenticate(wire, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	abandon := make(chan func(), 1)
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := e.AcceptAuthenticated(context.Background(), a, now, AcceptOptions{Running: func(fn func()) { abandon <- fn }}, func(devicesec.Header, []byte) (Completion, error) {
			<-release
			return Final([]byte("late success")), nil
		})
		done <- err
	}()
	mark := <-abandon
	mark()
	_, err, wait, found := e.Lookup(context.Background(), a, now)
	if !found || wait != nil || !errors.Is(err, ErrOutcomeUnknown) {
		close(release)
		<-done
		t.Fatal("abandoned execution remained waitable or final")
	}
	close(release)
	if err := <-done; !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("late completion=%v", err)
	}
	body, err, wait, found := e.Lookup(context.Background(), a, now)
	if !found || wait != nil || len(body) != 0 || !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatal("late callback replaced unknown with a final body")
	}
}

func TestReadOnlyDuplicatesShareInflightResultWithoutAcceptanceLog(t *testing.T) {
	c := newCurrentChain(t)
	e := c.machineEndpoint(t, filepath.Join(t.TempDir(), "security.db"))
	defer e.Close()
	client := c.clientEndpoint(t)
	defer client.Close()
	body, err := proto.Marshal(&pb.Command{Kind: &pb.Command_ReadBlobChunk{ReadBlobChunk: &pb.ReadBlobChunkRequest{
		Source: &pb.BlobReadSource{Source: &pb.BlobReadSource_SharedFile{SharedFile: &pb.SharedFileSource{SessionId: "session", FileId: "fixture"}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	now := uint64(time.Now().UnixMilli())
	wire, err := client.Prepare(devicesec.Header{Purpose: devicesec.Command, Kind: 5, Machine: c.machine.ID, Session: "session", Request: "readonly-inflight-request", Deadline: now + 60000}, nil, body)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := e.Authenticate(wire, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	result := make(chan error, 1)
	calls := 0
	go func() {
		_, err := e.AcceptWith(context.Background(), wire, nil, now, AcceptOptions{}, func(devicesec.Header, []byte) (Completion, error) {
			calls++
			close(entered)
			<-release
			return Final([]byte("block")), nil
		})
		result <- err
	}()
	<-entered
	_, err, wait, found := e.Lookup(context.Background(), prepared, now)
	if !found || err != nil || wait == nil {
		t.Fatal("read-only duplicate did not join the running call")
	}
	e.mu.Lock()
	rows := len(e.data.Accepted)
	runners := len(e.running)
	e.mu.Unlock()
	if rows != 0 || runners != 1 {
		t.Fatalf("read-only state: accepted=%d running=%d", rows, runners)
	}
	var persisted int
	if err = e.db.QueryRow("SELECT COUNT(*) FROM accepted").Scan(&persisted); err != nil || persisted != 0 {
		t.Fatalf("read-only call persisted: rows=%d err=%v", persisted, err)
	}
	once.Do(func() { close(release) })
	if err = <-result; err != nil {
		t.Fatal(err)
	}
	got, err := wait.Wait()
	if err != nil || string(got) != "block" {
		t.Fatalf("duplicate result=%q err=%v", got, err)
	}
	if _, err = e.Accept(wire, nil, now, func(devicesec.Header, []byte) (Completion, error) { calls++; return Final([]byte("fresh")), nil }); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("completed read-only result was cached: calls=%d", calls)
	}
	if err = e.db.QueryRow("SELECT COUNT(*) FROM accepted").Scan(&persisted); err != nil || persisted != 0 {
		t.Fatal("read-only completion wrote acceptance log")
	}
}

func TestWaiterGlobalBudgetAcrossIndependentKeys(t *testing.T) {
	c := newCurrentChain(t)
	e := c.machineEndpoint(t, "")
	defer e.Close()
	client := c.clientEndpoint(t)
	defer client.Close()
	now := uint64(time.Now().UnixMilli())
	release := make(chan struct{})
	done := make(chan error, 9)
	entered := make(chan struct{}, 9)
	var waiters []*ResultWaiter
	defer func() {
		close(release)
		for _, w := range waiters {
			w.Cancel()
			_, _ = w.Wait()
		}
		for range 9 {
			<-done
		}
	}()
	prepared := make([]*Authenticated, 9)
	for i := range 9 {
		wire, err := client.Prepare(devicesec.Header{Purpose: devicesec.Command, Kind: 5, Machine: c.machine.ID, Request: fmt.Sprintf("global-wait-key-%04d", i), Deadline: now + 60000}, nil, commandBody(t))
		if err != nil {
			t.Fatal(err)
		}
		prepared[i], err = e.Authenticate(wire, nil, now)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			_, err := e.Accept(wire, nil, now, func(devicesec.Header, []byte) (Completion, error) {
				entered <- struct{}{}
				<-release
				return Final(nil), nil
			})
			done <- err
		}()
	}
	for range 9 {
		<-entered
	}
	for i, p := range prepared {
		count := 31
		if i == 8 {
			count = 8
		}
		for range count {
			_, err, w, found := e.Lookup(context.Background(), p, now)
			if err != nil || w == nil || !found {
				t.Fatal("premature global waiter rejection")
			}
			waiters = append(waiters, w)
		}
	}
	_, err, w, found := e.Lookup(context.Background(), prepared[8], now)
	if w != nil {
		waiters = append(waiters, w)
	}
	if !found || w != nil || !errors.Is(err, ErrOutcomeUnknown) {
		t.Error("257th duplicate bypassed the global limit while its key still had room")
	}
}

// The callback has returned, but the endpoint lock still prevents publication.
// Abandonment must win here even though the old pre-lock check saw a live call.
func TestAbandonWhileFinalizationWaitsOnEndpointLock(t *testing.T) {
	for _, readOnly := range []bool{false, true} {
		t.Run(fmt.Sprintf("readonly=%t", readOnly), func(t *testing.T) {
			c := newCurrentChain(t)
			e := c.machineEndpoint(t, filepath.Join(t.TempDir(), "security.db"))
			defer e.Close()
			client := c.clientEndpoint(t)
			defer client.Close()
			body := commandBody(t)
			session := ""
			if readOnly {
				session = "fixture-session"
				var err error
				body, err = proto.Marshal(&pb.Command{Kind: &pb.Command_ReadBlobChunk{ReadBlobChunk: &pb.ReadBlobChunkRequest{
					Source: &pb.BlobReadSource{Source: &pb.BlobReadSource_SharedFile{SharedFile: &pb.SharedFileSource{SessionId: session, FileId: "fixture"}}},
				}}})
				if err != nil {
					t.Fatal(err)
				}
			}
			now := uint64(time.Now().UnixMilli())
			wire, err := client.Prepare(devicesec.Header{Purpose: devicesec.Command, Kind: 5, Machine: c.machine.ID, Session: session, Request: "contended-final-publication", Deadline: now + 60000}, nil, body)
			if err != nil {
				t.Fatal(err)
			}
			a, err := e.Authenticate(wire, nil, now)
			if err != nil {
				t.Fatal(err)
			}
			ready := make(chan func(), 1)
			release := make(chan struct{})
			result := make(chan error, 1)
			go func() {
				_, err := e.AcceptAuthenticated(context.Background(), a, now, AcceptOptions{Running: func(f func()) { ready <- f }}, func(devicesec.Header, []byte) (Completion, error) { <-release; return Final([]byte("success")), nil })
				result <- err
			}()
			abandon := <-ready
			_, err, wait, found := e.Lookup(context.Background(), a, now)
			if err != nil || wait == nil || !found {
				close(release)
				<-result
				t.Fatal("duplicate did not join execution")
			}
			defer wait.Cancel()
			e.mu.Lock()
			close(release)
			// One bounded scheduling interval, followed by a stack-state assertion;
			// there is no poll loop or assumption that sleep alone establishes order.
			time.Sleep(50 * time.Millisecond)
			stack := make([]byte, 1<<20)
			n := runtime.Stack(stack, true)
			blocked := false
			for _, g := range strings.Split(string(stack[:n]), "\n\n") {
				if strings.Contains(g, ".(*Endpoint).AcceptAuthenticated") && strings.Contains(g, ".(*Mutex).") {
					blocked = true
				}
			}
			if !blocked {
				e.mu.Unlock()
				<-result
				_, _ = wait.Wait()
				t.Fatal("finalizer did not block on the held endpoint lock")
			}
			abandon()
			e.mu.Unlock()
			if err := <-result; !errors.Is(err, ErrOutcomeUnknown) {
				t.Errorf("abandoned finalizer returned success: %v", err)
			}
			if body, err := wait.Wait(); len(body) != 0 || !errors.Is(err, ErrOutcomeUnknown) {
				t.Errorf("abandoned duplicate returned success: %q %v", body, err)
			}
			body, err, _, found = e.Lookup(context.Background(), a, now)
			if readOnly {
				if found {
					t.Error("completed read-only call retained a result")
				}
			} else if !found || len(body) != 0 || !errors.Is(err, ErrOutcomeUnknown) {
				t.Errorf("Lookup returned abandoned success: %q %v", body, err)
			}
			var finals int
			if err := e.db.QueryRow("SELECT COUNT(*) FROM accepted WHERE state=?", final).Scan(&finals); err != nil || finals != 0 {
				t.Errorf("persisted abandoned final: rows=%d err=%v", finals, err)
			}
		})
	}
}

func TestPublishedResultWinsBeforeLateAbandonment(t *testing.T) {
	c := newCurrentChain(t)
	e := c.machineEndpoint(t, "")
	defer e.Close()
	client := c.clientEndpoint(t)
	defer client.Close()
	now := uint64(time.Now().UnixMilli())
	wire, err := client.Prepare(devicesec.Header{Purpose: devicesec.Command, Kind: 5, Machine: c.machine.ID, Request: "publication-wins-decision", Deadline: now + 60000}, nil, commandBody(t))
	if err != nil {
		t.Fatal(err)
	}
	a, err := e.Authenticate(wire, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan func(), 1)
	release := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := e.AcceptAuthenticated(context.Background(), a, now, AcceptOptions{Running: func(f func()) { ready <- f }}, func(devicesec.Header, []byte) (Completion, error) { <-release; return Final([]byte("success")), nil })
		result <- err
	}()
	abandon := <-ready
	_, err, wait, found := e.Lookup(context.Background(), a, now)
	if err != nil || wait == nil || !found {
		close(release)
		<-result
		t.Fatal("duplicate did not join execution")
	}
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	abandon()
	if body, err := wait.Wait(); err != nil || string(body) != "success" {
		t.Fatalf("late abandonment replaced published result: %q %v", body, err)
	}
	if body, err, _, found := e.Lookup(context.Background(), a, now); !found || err != nil || string(body) != "success" {
		t.Fatalf("published result changed: %q %v", body, err)
	}
}

func TestEndpointEnvelopeVsApplicationBodyUnknownFields(t *testing.T) {
	c := newCurrentChain(t)
	machine := c.machineEndpoint(t, "")
	defer machine.Close()
	client := c.clientEndpoint(t)
	defer client.Close()
	now := uint64(time.Now().UnixMilli())

	// MachineMeta with unknown field on body opens cleanly, while outer Envelope / Header projection stay fail-closed.
	mmPlain, err := proto.Marshal(&pb.MachineMeta{Hostname: "macbook", ProtocolVersion: 18})
	if err != nil {
		t.Fatal(err)
	}
	mmWithUnknown := append(append([]byte(nil), mmPlain...), 0xb8, 0x3e, 0x01) // tag 999 varint 1
	wire, err := machine.Prepare(devicesec.Header{Purpose: devicesec.MachineMeta, Kind: 4, Machine: c.machine.ID, Seq: 1}, nil, mmWithUnknown)
	if err != nil {
		t.Fatal(err)
	}
	env, err := Envelope(wire)
	if err != nil {
		t.Fatal(err)
	}
	gotWire, err := FromEnvelope(env)
	if err != nil {
		t.Fatalf("clean FromEnvelope: %v", err)
	}
	h, opened, err := client.Open(gotWire, nil, true, now)
	if err != nil {
		t.Fatalf("Open MachineMeta with unknown field: %v", err)
	}
	if err := ValidateBody(h, opened); err != nil {
		t.Fatalf("ValidateBody MachineMeta with unknown field: %v", err)
	}

	rawEnv, _ := proto.Marshal(env)
	var envOuterUnknown pb.Envelope
	if err := proto.Unmarshal(append(rawEnv, 0xb8, 0x3e, 0x01), &envOuterUnknown); err != nil {
		t.Fatal(err)
	}
	if _, err := FromEnvelope(&envOuterUnknown); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("outer Envelope unknown field err = %v, want ErrInvalid", err)
	}

	envBadProj := proto.CloneOf(env)
	envBadProj.Header = append(append([]byte(nil), env.Header...), 0xb8, 0x3e, 0x01)
	if _, err := FromEnvelope(envBadProj); !errors.Is(err, devicesec.ErrUntrusted) {
		t.Fatalf("Header projection unknown field err = %v, want ErrUntrusted", err)
	}

	// FinalRejected durable recording in AcceptAuthenticated.
	futureCmdPlain, err := proto.Marshal(&pb.Command{ProtocolVersion: 18})
	if err != nil {
		t.Fatal(err)
	}
	futureCmdPlain = append(futureCmdPlain, 0xfa, 0x3e, 0x02, 0x08, 0x01) // tag 999 bytes {1:1}
	cmdWire, err := client.Prepare(devicesec.Header{Purpose: devicesec.Command, Kind: 5, Machine: c.machine.ID, Request: "future-cmd-0123456789", Deadline: now + 60000}, nil, futureCmdPlain)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := machine.Authenticate(cmdWire, nil, now)
	if err != nil {
		t.Fatalf("Authenticate future Command: %v", err)
	}
	rejResBytes, _ := proto.Marshal(&pb.CommandResult{Outcome: "rejected", Reason: "unsupported_command", ErrorCode: "unimplemented"})
	gotBytes, err := machine.AcceptAuthenticated(context.Background(), auth, now, AcceptOptions{}, func(devicesec.Header, []byte) (Completion, error) {
		return FinalRejected(rejResBytes), nil
	})
	if err != nil || !bytes.Equal(gotBytes, rejResBytes) {
		t.Fatalf("AcceptAuthenticated FinalRejected got (%x, %v)", gotBytes, err)
	}
	// Replay returns the same durable rejected bytes without re-invoking callback.
	replayed, err := machine.AcceptAuthenticated(context.Background(), auth, now, AcceptOptions{}, func(devicesec.Header, []byte) (Completion, error) {
		t.Fatal("replayed FinalRejected re-invoked callback")
		return Undetermined(), nil
	})
	if err != nil || !bytes.Equal(replayed, rejResBytes) {
		t.Fatalf("replayed FinalRejected got (%x, %v)", replayed, err)
	}
}
