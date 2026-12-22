package relay

import (
	"context"
	"crypto/ed25519"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// republishBackend has one running session and two that ended at different times.
type republishBackend struct {
	publishBackend
	root    string
	renamed *atomic.Bool // gives every session a new title
}

func (republishBackend) SessionIDs() []string { return []string{"ended-old", "running", "ended-new"} }
func (b republishBackend) SessionDir(id string) string {
	return b.root + "/" + id
}
func (b republishBackend) SessionInfo(id string) (*pb.Session, error) {
	info := &pb.Session{Id: id, Title: "title-" + id, Status: pb.SessionStatus_SESSION_STATUS_IDLE}
	switch id {
	case "ended-old":
		info.Status, info.EndedAt = pb.SessionStatus_SESSION_STATUS_EXITED, timestamppb.New(time.Unix(1000, 0))
	case "ended-new":
		info.Status, info.EndedAt = pb.SessionStatus_SESSION_STATUS_EXITED, timestamppb.New(time.Unix(2000, 0))
	default:
		info.LastSeq = 1
	}
	if b.renamed.Load() {
		info.Title = "renamed"
	}
	return info, nil
}
func (republishBackend) EachEvents(id string, after uint64, fn func(*pb.Event) error) (<-chan struct{}, error) {
	if id == "running" && after == 0 {
		return make(chan struct{}), fn(&pb.Event{Seq: 1, SessionId: id, Kind: &pb.Event_AgentMessage{AgentMessage: &pb.AgentMessage{Text: "new"}}})
	}
	return make(chan struct{}), nil
}
func (republishBackend) EachEventsBackward(string, uint64, func(*pb.Event) error) error { return nil }

type republishMachine struct {
	remoteagentv1connect.MachineServiceClient
	mu       sync.Mutex
	order    []string
	stored   map[string]*pb.Envelope
	uploaded []string
	hold     chan struct{} // when set, PutSession waits on it
	onPut    func(id string)
}

func (m *republishMachine) ListSessionHeads(context.Context, *connect.Request[pb.ListSessionHeadsRequest]) (*connect.Response[pb.ListSessionHeadsResponse], error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	res := &pb.ListSessionHeadsResponse{}
	for id, env := range m.stored {
		res.Sessions = append(res.Sessions, &pb.SessionHead{SessionId: id, MetaRevision: headerOfSecurity(env).Seq})
	}
	return connect.NewResponse(res), nil
}
func (m *republishMachine) PutMachine(context.Context, *connect.Request[pb.PutMachineRequest]) (*connect.Response[pb.PutMachineResponse], error) {
	return connect.NewResponse(&pb.PutMachineResponse{}), nil
}
func (m *republishMachine) PutSession(ctx context.Context, r *connect.Request[pb.PutSessionRequest]) (*connect.Response[pb.PutSessionResponse], error) {
	if m.hold != nil && r.Msg.SessionId != "running" {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-m.hold:
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.onPut != nil {
		m.onPut(r.Msg.SessionId)
	}
	m.order = append(m.order, r.Msg.SessionId)
	m.stored[r.Msg.SessionId] = r.Msg.Meta
	return connect.NewResponse(&pb.PutSessionResponse{}), nil
}
func (m *republishMachine) UploadEvents(_ context.Context, r *connect.Request[pb.UploadEventsRequest]) (*connect.Response[pb.UploadEventsResponse], error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.uploaded = append(m.uploaded, r.Msg.SessionId)
	return connect.NewResponse(&pb.UploadEventsResponse{LastSeq: r.Msg.Events[len(r.Msg.Events)-1].Seq}), nil
}
func (m *republishMachine) takeOrder() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.order
	m.order = nil
	return out
}

func newRepublishConn(t *testing.T) (*conn, *republishMachine, *testSecurityKeys) {
	t.Helper()
	t.Setenv("REMOTE_AGENT_HOME", t.TempDir())
	b := republishBackend{root: t.TempDir(), renamed: &atomic.Bool{}}
	m := &republishMachine{stored: map[string]*pb.Envelope{}}
	c := &conn{r: New(b), acct: &Account{Server: "https://example.com"}, machine: m, publishNow: make(chan struct{}, 1)}
	keys := initializeTestSecurityKeys(t, c)
	for _, id := range b.SessionIDs() {
		if err := os.MkdirAll(b.SessionDir(id), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := c.sessionKey(id, false); err != nil {
			t.Fatal(err)
		}
	}
	return c, m, keys
}

// Adding or removing a device rotates the content key but must not re-send the
// stored sessions: a device added later reads them through the key chain. Only
// a recovery, which cuts that chain, re-seals everything.
func TestOnlyRecoveryRepublishesEverySession(t *testing.T) {
	c, m, keys := newRepublishConn(t)
	ctx := context.Background()
	publish := func(want ...string) {
		t.Helper()
		if err := c.ensurePublished(ctx); err != nil {
			t.Fatal(err)
		}
		if got := m.takeOrder(); !slices.Equal(got, want) {
			t.Fatalf("sent %v, want %v", got, want)
		}
		_, head, _ := c.security.endpoint.Snapshot()
		if marker, err := readPublishedEpoch(); err != nil || marker != head.Core.ContentEpoch {
			t.Fatalf("marker %d %v, want %d", marker, err, head.Core.ContentEpoch)
		}
	}
	full := []string{"running", "ended-new", "ended-old"}
	publish(full...)

	now := func() uint64 { return uint64(time.Now().UnixMilli()) }
	states := slices.Clone(keys.states)
	install := func(s devicesec.State, proof *devicesec.RecoveryStatement, ed ed25519.PrivateKey, seed []byte) devicesec.LeaseCertificate {
		t.Helper()
		if err := c.security.endpoint.Install([]devicesec.State{s}, []*devicesec.RecoveryStatement{proof}); err != nil {
			t.Fatal(err)
		}
		lease, err := deviceauth.BuildLeasePQ(s, ed, seed, s.Core.IssuedAt)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.security.endpoint.InstallLease(lease, now()); err != nil {
			t.Fatal(err)
		}
		states = append(states, s)
		return lease
	}
	newClient := func() (ed25519.PrivateKey, []byte, []byte, devicesec.Member) {
		t.Helper()
		_, ed, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		x, xpub, err := deviceauth.NewXKey()
		if err != nil {
			t.Fatal(err)
		}
		seed, pub, err := deviceauth.NewMLKEM768Key()
		if err != nil {
			t.Fatal(err)
		}
		member, err := devicesec.NewMemberPQ(ed.Public().(ed25519.PublicKey), xpub, pub, devicesec.Client)
		if err != nil {
			t.Fatal(err)
		}
		keys.mlkemPubs[member.ID] = pub
		return ed, x, seed, member
	}
	secret := func(b byte) []byte { return append(make([]byte, 31), b) }

	// Add a device.
	ed, x, seed, tablet := newClient()
	added, err := deviceauth.BuildPairStatePQ(states[len(states)-1], tablet, keys.mlkemPubs, keys.secret, secret(3), keys.phone, keys.phoneMLDSASeed, now())
	if err != nil {
		t.Fatal(err)
	}
	lease := install(added, nil, keys.phone, keys.phoneMLDSASeed)
	publish()
	pin, _, _ := c.security.endpoint.Snapshot()
	reader, err := deviceauth.InitEndpointPQ("", pin, states, make([]*devicesec.RecoveryStatement, len(states)), tablet.ID, ed.Seed(), x, seed, lease)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for id, env := range m.stored {
		wire, err := deviceauth.FromEnvelope(env)
		if err != nil {
			t.Fatal(err)
		}
		h, plain, err := reader.Open(wire, nil, true, now())
		if err != nil {
			t.Fatalf("the added device cannot read %s: %v", id, err)
		}
		if plain, err = deviceauth.Unpack(h, plain); err != nil {
			t.Fatal(err)
		}
		var info pb.Session
		if err := proto.Unmarshal(plain, &info); err != nil || info.Title != "title-"+id {
			t.Fatalf("session %s read as %q: %v", id, info.Title, err)
		}
	}

	// Remove it again, with one checkpoint still owed: only that one is sent.
	removed, err := deviceauth.BuildMembershipStatePQ(added, slices.DeleteFunc(slices.Clone(added.Core.Members), func(m devicesec.Member) bool { return m.ID == tablet.ID }),
		[]string{tablet.ID}, keys.mlkemPubs, secret(3), secret(4), keys.phone, keys.phoneMLDSASeed, now())
	if err != nil {
		t.Fatal(err)
	}
	install(removed, nil, keys.phone, keys.phoneMLDSASeed)
	mldsa := func() (seed, pub []byte) {
		t.Helper()
		seed, pub, err := deviceauth.NewMLDSA65Key()
		if err != nil {
			t.Fatal(err)
		}
		return seed, pub
	}
	// A new recovery code keeps the content key, so its state has no PrevSecret.
	_, codePQ := mldsa()
	rotated, err := deviceauth.BuildRecoveryKeyRotationPQ(removed, keys.mlkemPubs, secret(4), [32]byte{7}, codePQ, keys.phone, keys.phoneMLDSASeed, now())
	if err != nil {
		t.Fatal(err)
	}
	install(rotated, nil, keys.phone, keys.phoneMLDSASeed)
	c.markCheckpointDirty("ended-old")
	publish("ended-old")

	// Hand authority over to a newly added phone.
	nextEd, _, _, successor := newClient()
	nextSeed, nextPub := mldsa()
	joined, err := deviceauth.BuildPairStatePQ(rotated, successor, keys.mlkemPubs, secret(4), secret(5), keys.phone, keys.phoneMLDSASeed, now())
	if err != nil {
		t.Fatal(err)
	}
	install(joined, nil, keys.phone, keys.phoneMLDSASeed)
	_, recEd, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	recSeed, recPub := mldsa()
	handed, err := deviceauth.BuildHandoffPQ(joined, successor.ID, nextPub, [32]byte(recEd.Public().(ed25519.PublicKey)), recPub, keys.mlkemPubs, secret(5), secret(6), keys.phone, keys.phoneMLDSASeed, now())
	if err != nil {
		t.Fatal(err)
	}
	install(handed, nil, nextEd, nextSeed)
	publish()

	// Recover on a new phone.
	newEd, _, _, phone := newClient()
	mldsaSeed, mldsaPub := mldsa()
	_, nextRecPQ := mldsa()
	recovered, proof, err := deviceauth.BuildRecoveryPQ(handed, phone, []devicesec.Member{keys.machine, phone}, keys.mlkemPubs, secret(7), newEd, mldsaSeed, mldsaPub, recEd, recSeed, [32]byte{8}, nextRecPQ, now())
	if err != nil {
		t.Fatal(err)
	}
	install(recovered, &proof, newEd, mldsaSeed)
	publish(full...)
}

// A change made while a republish is under way must not be overwritten by what
// the republish read at its start.
func TestRepublishSendsMetadataAsOfEachPut(t *testing.T) {
	c, m, _ := newRepublishConn(t)
	m.onPut = func(id string) {
		if id == "running" {
			c.r.backend.(republishBackend).renamed.Store(true)
		}
	}
	if err := c.ensurePublished(context.Background()); err != nil {
		t.Fatal(err)
	}
	var info pb.Session
	if _, err := openTestSecureMessage(c, nil, m.stored["ended-old"], &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_SESSION_META, MachineId: c.acct.DeviceID, SessionId: "ended-old"}, &info); err != nil {
		t.Fatal(err)
	}
	if info.Title != "renamed" {
		t.Fatalf("republish sent the old title %q", info.Title)
	}
}

// When a republish sends a passing state, the session sync must still send the
// state the session returned to.
func TestSyncRestoresMetadataAfterRepublish(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, m, _ := newRepublishConn(t)
		renamed := c.r.backend.(republishBackend).renamed
		title := func(id string) string {
			t.Helper()
			m.mu.Lock()
			env := m.stored[id]
			m.mu.Unlock()
			var info pb.Session
			if _, err := openTestSecureMessage(c, nil, env, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_SESSION_META, MachineId: c.acct.DeviceID, SessionId: id}, &info); err != nil {
				t.Error(err)
			}
			return info.Title
		}
		ctx, cancel := context.WithCancel(context.Background())
		var loops sync.WaitGroup
		loops.Go(func() { c.publishLoop(ctx) })
		time.Sleep(4 * c.r.syncInterval) // ended sessions sync one at a time
		synctest.Wait()
		ids := []string{"running", "ended-old"}
		renamed.Store(true)
		for _, id := range ids {
			c.markCheckpointDirty(id)
		}
		if err := c.ensurePublished(ctx); err != nil {
			t.Error(err)
		}
		for _, id := range ids {
			if got := title(id); got != "renamed" {
				t.Errorf("republish sent %q", got)
			}
		}
		renamed.Store(false)
		time.Sleep(4 * c.r.syncInterval)
		synctest.Wait()
		for _, id := range ids {
			if got := title(id); got != "title-"+id {
				t.Errorf("relay kept the passing title %q for %s", got, id)
			}
		}
		cancel()
		loops.Wait()
	})
}

// A machine that learns of its own removal must not vouch for later epochs: its
// replacement identity reads the same marker and has to republish everything.
func TestRemovedMachineLeavesPublishedMarker(t *testing.T) {
	c, _, keys := newRepublishConn(t)
	if err := c.ensurePublished(context.Background()); err != nil {
		t.Fatal(err)
	}
	before, err := readPublishedEpoch()
	if err != nil {
		t.Fatal(err)
	}
	head := keys.states[len(keys.states)-1]
	phone := slices.DeleteFunc(slices.Clone(head.Core.Members), func(m devicesec.Member) bool { return m.ID == keys.machine.ID })
	removed, err := deviceauth.BuildMembershipStatePQ(head, phone, []string{keys.machine.ID}, keys.mlkemPubs, keys.secret, append(make([]byte, 31), 3), keys.phone, keys.phoneMLDSASeed, uint64(time.Now().UnixMilli()))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.security.endpoint.Install([]devicesec.State{removed}, []*devicesec.RecoveryStatement{nil}); err != nil {
		t.Fatal(err)
	}
	_ = c.ensurePublished(context.Background()) // a removed machine cannot seal
	if after, err := readPublishedEpoch(); err != nil || after != before {
		t.Fatalf("marker %d %v after removal, want %d", after, err, before)
	}
}

// A full republish takes minutes with many sessions; events of a running
// session may wait for it only briefly.
func TestFullRepublishHoldsBackEventsOnlyBriefly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, m, _ := newRepublishConn(t)
		m.hold = make(chan struct{})
		ctx, cancel := context.WithCancel(context.Background())
		var loops sync.WaitGroup
		loops.Go(func() { c.checkpointLoop(ctx) })
		loops.Go(func() { c.publishLoop(ctx) })
		time.Sleep(publishHoldBudget)
		synctest.Wait()
		m.mu.Lock()
		uploaded := slices.Clone(m.uploaded)
		m.mu.Unlock()
		if !slices.Equal(uploaded, []string{"running"}) {
			t.Errorf("uploaded %v while the republish was held", uploaded)
		}
		if _, err := readPublishedEpoch(); err == nil {
			t.Error("marker written before the republish finished")
		}
		// Restart the sync while checkpointLoop's own pass is held.
		time.Sleep(51 * time.Second)
		c.publishNow <- struct{}{}
		time.Sleep(publishHoldBudget)
		synctest.Wait()
		m.mu.Lock()
		uploaded = slices.Clone(m.uploaded)
		m.mu.Unlock()
		if !slices.Equal(uploaded, []string{"running", "running"}) {
			t.Errorf("uploaded %v after restarting beside a held pass", uploaded)
		}
		close(m.hold)
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if _, err := readPublishedEpoch(); err != nil {
			t.Errorf("republish did not finish: %v", err)
		}
		cancel()
		loops.Wait()
	})
}
