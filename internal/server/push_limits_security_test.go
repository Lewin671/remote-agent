package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"sync/atomic"
)

func TestNotificationDedupeStateIsBounded(t *testing.T) {
	t.Parallel()
	ts := newTestServer(t)
	p := ts.srv.push
	st := ts.srv.store.tenant
	// One account has a share of the state; it cannot take the rest.
	for i := range maxAccountPushRecent {
		if err := p.notify(context.Background(), st("a"), "s", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.notify(context.Background(), st("a"), "s", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, "overflow"); !errors.Is(err, errPushBusy) {
		t.Fatalf("one account's notification state is unbounded: %v", err)
	}
	if err := p.notify(context.Background(), st("b"), "s", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, "overflow"); err != nil {
		t.Fatalf("one account's notifications used up another's: %v", err)
	}
	// All of them together have a bound too.
	for i := 0; len(p.regular.recent) < maxPushRecent; i++ {
		acct := fmt.Sprintf("acct-%d", i/maxAccountPushRecent)
		if err := p.notify(context.Background(), st(acct), "s", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.notify(context.Background(), st("c"), "s", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, "overflow"); !errors.Is(err, errPushBusy) {
		t.Fatalf("unbounded notification state: %v", err)
	}
	if len(p.regular.recent) != maxPushRecent {
		t.Fatalf("dedupe map grew to %d", len(p.regular.recent))
	}
	// Replays remain successful without consuming capacity.
	if err := p.notify(context.Background(), st("a"), "s", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, "0"); err != nil {
		t.Fatal(err)
	}
	// Expired state is swept before capacity is checked.
	p.mu.Lock()
	for k, r := range p.regular.recent {
		p.regular.recent[k] = pushRecent{acct: r.acct, at: time.Now().Add(-pushDedupe)}
	}
	p.mu.Unlock()
	if err := p.notify(context.Background(), st("c"), "s", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, "overflow"); err != nil {
		t.Fatal(err)
	}
	if len(p.regular.recent) != 1 {
		t.Fatalf("expired state retained: %d", len(p.regular.recent))
	}
}

func TestNotificationDeliveriesAreBoundedAndOverloadIsRetryable(t *testing.T) {
	ts := newTestServer(t)
	p := ts.srv.push
	st := ts.srv.store.tenant
	blocked := make(chan struct{})
	completed := make(chan struct{}, maxPushDeliveries*2)
	p.client = &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		<-blocked
		completed <- struct{}{}
		return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})}
	// Each account has two clients subscribed, each with its own endpoint.
	accounts := maxPushDeliveries / maxAccountPushDeliveries
	for a := range accounts + 1 {
		seedPushAccount(t, ts, fmt.Sprint("acct-", a), fmt.Sprint(a, "-client-a"), fmt.Sprint(a, "-client-b"))
		for _, id := range []string{"a", "b"} {
			sub := pushSubscription(t, fmt.Sprintf("https://push.example/endpoint/%d/%s", a, id))
			if err := p.subscribe(context.Background(), st(fmt.Sprint("acct-", a)), fmt.Sprint(a, "-client-", id), sub, []pb.NotifyKind{pb.NotifyKind_NOTIFY_KIND_ATTENTION}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// One account fills its own share and no more.
	for i := range maxAccountPushDeliveries / 2 {
		if err := p.notify(context.Background(), st("acct-0"), "s", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.notify(context.Background(), st("acct-0"), "s", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, "retry"); !errors.Is(err, errPushBusy) {
		t.Fatalf("one account's concurrent pushes are unbounded: %v", err)
	}
	// The others fill the relay's.
	for a := 1; a < accounts; a++ {
		for i := range maxAccountPushDeliveries / 2 {
			if err := p.notify(context.Background(), st(fmt.Sprint("acct-", a)), "s", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, fmt.Sprint(i)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(p.regular.deliveries) != maxPushDeliveries {
		t.Fatalf("deliveries=%d", len(p.regular.deliveries))
	}
	last := st(fmt.Sprint("acct-", accounts))
	if err := p.notify(context.Background(), last, "s", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, "retry"); !errors.Is(err, errPushBusy) {
		t.Fatalf("unbounded concurrent pushes: %v", err)
	}
	if _, ok := p.regular.recent[pushRecentKey(last.acct, "s", pb.NotifyKind_NOTIFY_KIND_ATTENTION, "retry")]; ok {
		t.Fatal("rejected notification consumed its dedupe key")
	}
	close(blocked)
	deadline := time.Now().Add(10 * time.Second)
	for len(p.regular.deliveries) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("delivery slots leaked")
		}
		time.Sleep(time.Millisecond)
	}
	if err := p.notify(context.Background(), last, "s", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, "retry"); err != nil {
		t.Fatalf("retry after overload: %v", err)
	}
	// Wait for the retry's asynchronous network calls before closing SQLite.
	for len(p.regular.deliveries) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("retry delivery slots leaked")
		}
		time.Sleep(time.Millisecond)
	}
	if len(completed) != maxPushDeliveries+2 {
		t.Fatalf("unexpected delivery count: %d", len(completed))
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.regular.busy) != 0 {
		t.Fatalf("deliveries in flight still counted: %v", p.regular.busy)
	}
}

func TestNotificationRetainedKeysHaveBoundedBytes(t *testing.T) {
	ts := newTestServer(t)
	p := ts.srv.push
	sid := strings.Repeat("s", 512<<10)
	for i := range 8 {
		if err := p.notify(context.Background(), ts.tenant(), sid, pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	for key := range p.regular.recent {
		if len(key) > 66 {
			t.Fatalf("retained notification key has %d bytes", len(key))
		}
	}
	// Routing identifiers containing delimiters cannot suppress each other.
	kind := pb.NotifyKind_NOTIFY_KIND_ATTENTION
	if pushRecentKey("acct", "a/"+kind.String()+"/b", kind, "x") == pushRecentKey("acct", "a", kind, "b/"+kind.String()+"/x") ||
		pushRecentKey("acct/a", "s", kind, "x") == pushRecentKey("acct", "a/s", kind, "x") {
		t.Fatal("ambiguous notification field framing")
	}
}

func TestNotificationKeysAreScopedToSession(t *testing.T) {
	ts := newTestServer(t)
	p := ts.srv.push
	if err := p.notify(context.Background(), ts.tenant(), "s-a", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, "same"); err != nil {
		t.Fatal(err)
	}
	if err := p.notify(context.Background(), ts.tenant(), "s-b", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, "same"); err != nil {
		t.Fatal(err)
	}
	if len(p.regular.recent) != 2 {
		t.Fatal("one session suppressed another session's notification")
	}
	// Nor does one account another's, with the same session ID and key.
	if err := p.notify(context.Background(), ts.srv.store.tenant("other"), "s-a", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, "same"); err != nil {
		t.Fatal(err)
	}
	if len(p.regular.recent) != 3 {
		t.Fatal("one account suppressed another account's notification")
	}
}

func TestInvalidNotificationKindsReturnErrorWithoutPanic(t *testing.T) {
	ts := newTestServer(t)
	cp, cid, _ := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup")
	c := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, cp, cid)))
	for _, kind := range []pb.NotifyKind{-1, 0, 1000} {
		for _, typ := range []pb.PushType{pb.PushType_PUSH_TYPE_WEB_PUSH, pb.PushType_PUSH_TYPE_FCM} {
			target := "fcm-token"
			if typ == pb.PushType_PUSH_TYPE_WEB_PUSH {
				target = pushSubscription(t, "https://push.example/endpoint")
			}
			_, err := c.SetPushTarget(context.Background(), connect.NewRequest(&pb.SetPushTargetRequest{Type: typ, Target: target, Kinds: []pb.NotifyKind{kind}}))
			if connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Fatalf("invalid kind %d caused unexpected response: %v", kind, err)
			}
		}
	}
}

func TestOwnerCombinedPushTargetsDoNotBlackhole(t *testing.T) {
	fake := newFakeFCM(t)
	ts := newTestServerWithConfig(t, Config{FCMServiceAccount: fake.account})
	p := ts.srv.push
	p.fcm.sendURL = fake.srv.URL + "/send"
	var webSent atomic.Int32
	p.client = &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		webSent.Add(1)
		return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})}
	acct := "owner-acct"
	// Owner plan allows 32 devices; each with both WebPush and FCM gives 64 targets.
	const ownerDevices = 32
	devIDs := make([]string, ownerDevices)
	for i := range ownerDevices {
		devIDs[i] = fmt.Sprintf("dev-%02d", i)
	}
	seedPushAccount(t, ts, acct, devIDs...)
	st := ts.srv.store.tenant(acct)
	ctx := context.Background()
	kinds := []pb.NotifyKind{pb.NotifyKind_NOTIFY_KIND_ATTENTION}
	for i := range ownerDevices {
		devID := devIDs[i]
		sub := pushSubscription(t, fmt.Sprintf("https://push.example/endpoint/%d", i))
		if err := p.subscribe(ctx, st, devID, sub, kinds); err != nil {
			t.Fatal(err)
		}
		if err := p.setFCM(ctx, st, devID, fmt.Sprintf("fcm-tok-%d", i), kinds); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.notify(ctx, st, "s1", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, "owner-64"); err != nil {
		t.Fatalf("64 combined owner push targets failed: %v", err)
	}
	waitFor(t, "all 64 targets delivered", func() bool {
		return webSent.Load() == ownerDevices && fake.count() == ownerDevices
	})
}

func TestSecurityPushIsolatedFromRegularTrafficAndRetries(t *testing.T) {
	ts, head, oldRecovery, c := recoveryFixture(t)
	ctx := context.Background()
	p := ts.srv.push
	var secSent atomic.Int32
	p.client = &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		secSent.Add(1)
		return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})}
	sub := pushSubscription(t, "https://push.example/authority-security")
	if err := p.subscribe(ctx, ts.tenant(), c.phoneID, sub, []pb.NotifyKind{pb.NotifyKind_NOTIFY_KIND_SECURITY}); err != nil {
		t.Fatal(err)
	}

	// Exhaust regular push deliveries and regular dedupe capacity completely.
	p.mu.Lock()
	for len(p.regular.deliveries) < cap(p.regular.deliveries) {
		p.regular.deliveries <- struct{}{}
	}
	p.regular.busy[ts.acct()] = maxAccountPushDeliveries
	for i := range maxAccountPushRecent {
		p.regular.recordRecentLocked(fmt.Sprintf("d/fill-%d", i), ts.acct(), time.Now())
	}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		for len(p.regular.deliveries) > 0 {
			<-p.regular.deliveries
		}
		delete(p.regular.busy, ts.acct())
		p.mu.Unlock()
	}()

	// Regular notify is rejected with errPushBusy...
	if err := p.notify(ctx, ts.tenant(), "s", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, "blocked"); !errors.Is(err, errPushBusy) {
		t.Fatalf("regular notify unexpectedly succeeded: %v", err)
	}
	// ...but NOTIFY_KIND_SECURITY still succeeds via its dedicated pool!
	if err := p.notifyDevice(ctx, ts.tenant(), c.phoneID, "", pb.NotifyKind_NOTIFY_KIND_SECURITY, nil, "security/isolated"); err != nil {
		t.Fatalf("security push starved by regular push load: %v", err)
	}
	waitFor(t, "isolated security push delivered", func() bool { return secSent.Load() == 1 })

	// MachineService.Notify must reject NOTIFY_KIND_SECURITY.
	c.states = append(c.states, head)
	mp, mid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_MACHINE, "")
	if err != nil {
		t.Fatal(err)
	}
	mc := remoteagentv1connect.NewMachineServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, mp, mid)))
	if _, err := mc.Notify(ctx, connect.NewRequest(&pb.NotifyRequest{Kind: pb.NotifyKind_NOTIFY_KIND_SECURITY})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("MachineService.Notify accepted NOTIFY_KIND_SECURITY: %v", err)
	}

	// SubmitRecovery logs and retries when security push initially fails.
	ts.srv.recovery.notifyRetryBase = 15 * time.Millisecond
	p.mu.Lock()
	p.security.busy[ts.acct()] = maxAccountSecurityPushDeliveries
	p.mu.Unlock()

	// Note: ts.register added a member on top of c.states; fetch current head.
	curHead, _, err := ts.tenant().securityHead(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// If head's RecoveryEd was overwritten or matches head, use head from fixture
	// when curHead kept the rotated recovery key.
	_ = head
	rec := buildRecovery(t, curHead, oldRecovery, c.mlkemPubs, 0xaa)
	pc := remoteagentv1connect.NewRecoveryServiceClient(http.DefaultClient, ts.url)
	_ = submitRecovery(t, pc, rec)
	if secSent.Load() != 1 {
		t.Fatalf("expected initial security push to be deferred while security pool full, got %d", secSent.Load())
	}
	// Release security pool capacity -> retry worker delivers the takeover alert.
	p.mu.Lock()
	delete(p.security.busy, ts.acct())
	p.mu.Unlock()
	waitFor(t, "retried SubmitRecovery security push delivered", func() bool { return secSent.Load() == 2 })
}
