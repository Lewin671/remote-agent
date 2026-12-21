package remoteclient

import (
	"connectrpc.com/connect"
	"context"
	"crypto/ed25519"
	"errors"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/e2e"
	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"
)

// wsServer serves one WebSocket per request with handle.
func wsServer(t *testing.T, handle func(ctx context.Context, ws *websocket.Conn)) *httptest.Server {
	t.Helper()
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ws.SetReadLimit(4 << 20)
		handle(r.Context(), ws)
	}))
	t.Cleanup(hs.Close)
	return hs
}

func TestStreamFailsOnGarbledFirstFrame(t *testing.T) {
	hs := wsServer(t, func(ctx context.Context, ws *websocket.Conn) {
		if _, _, err := ws.Read(ctx); err != nil {
			return
		}
		ws.Write(ctx, websocket.MessageBinary, []byte{0xff})
		ws.Read(ctx) // hold the connection open until the client leaves
	})
	c := &Client{Server: hs.URL, token: "t"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := c.Stream(ctx)
	if err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stream = %v, want a frame error before the deadline", err)
	}
}

func TestStreamGivesUpWhenContextEnds(t *testing.T) {
	hs := wsServer(t, func(ctx context.Context, ws *websocket.Conn) {
		ws.Read(ctx) // read the hello and never answer
		ws.Read(ctx)
	})
	c := &Client{Server: hs.URL, token: "t"}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := c.Stream(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stream = %v, want the deadline", err)
	}
}

func TestTermSendKeepsSeqOrderAcrossGoroutines(t *testing.T) {
	const senders, each = 8, 50
	key := e2e.NewKey()
	client, machine, machineID := syntheticTerminalSecurity(t)
	want := &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_TERMINAL_INPUT, MachineId: machineID, SessionId: "0123456789abcdef0123456789abcdef", RequestId: "fedcba9876543210fedcba9876543210"}
	got := make(chan error, 1)
	hs := wsServer(t, func(ctx context.Context, ws *websocket.Conn) {
		var last uint64
		for i := 0; i < senders*each; i++ {
			_, b, err := ws.Read(ctx)
			if err != nil {
				got <- err
				return
			}
			env := &pb.Envelope{}
			if err := proto.Unmarshal(b, env); err != nil {
				got <- err
				return
			}
			wire, err := deviceauth.FromEnvelope(env)
			if err != nil {
				got <- err
				return
			}
			secureHeader, _, err := machine.Open(wire, key, true, uint64(time.Now().UnixMilli()))
			h := deviceauth.Projection(secureHeader)
			if err == nil {
				err = e2e.Expect(h, want)
			}
			if err != nil {
				got <- err
				return
			}
			if h.Seq != last+1 {
				got <- errors.New("frame out of order")
				return
			}
			last = h.Seq
		}
		got <- nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(hs.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	term := &Term{c: client, s: Session{MachineID: machineID, ID: want.SessionId, Key: key}, ws: ws, stream: want.RequestId}
	var wg sync.WaitGroup
	for range senders {
		wg.Go(func() {
			for range each {
				if err := term.Send(ctx, &pb.TerminalFrame{Kind: &pb.TerminalFrame_Input{Input: []byte("x")}}); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	if err := <-got; err != nil {
		t.Fatal(err)
	}
}

type syntheticInspect struct {
	head      devicesec.State
	secret    []byte
	ed        ed25519.PrivateKey
	mldsaSeed []byte
	mlkemPubs map[string][]byte
}

func syntheticTerminalSecurity(t *testing.T, inspect ...func(syntheticInspect)) (*Client, *deviceauth.Endpoint, string) {
	t.Helper()
	_, phoneEd, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, pxpub, err := deviceauth.NewXKey()
	if err != nil {
		t.Fatal(err)
	}
	_, pMLKemPub, err := deviceauth.NewMLKEM768Key()
	if err != nil {
		t.Fatal(err)
	}
	pMLDSASeed, pMLDSAPub, err := deviceauth.NewMLDSA65Key()
	if err != nil {
		t.Fatal(err)
	}
	_, recPQPub, err := deviceauth.NewMLDSA65Key()
	if err != nil {
		t.Fatal(err)
	}
	phone, err := devicesec.NewMemberPQ(phoneEd.Public().(ed25519.PublicKey), pxpub, pMLKemPub, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	var recPub [32]byte
	recPub[0] = 1
	secret := make([]byte, 32)
	secret[0] = 1
	var domain devicesec.Hash
	domain[0] = 1
	now := uint64(time.Now().UnixMilli())
	genesis, err := deviceauth.BuildGenesisPQ("0123456789abcdef0123456789abcdef", domain, phone, pMLKemPub, recPub, recPQPub, secret, phoneEd, pMLDSASeed, pMLDSAPub, now)
	if err != nil {
		t.Fatal(err)
	}
	pin, _ := genesis.Pin()
	_, med, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	mx, mxpub, err := deviceauth.NewXKey()
	if err != nil {
		t.Fatal(err)
	}
	mMLKemSeed, mMLKemPub, err := deviceauth.NewMLKEM768Key()
	if err != nil {
		t.Fatal(err)
	}
	mm, err := devicesec.NewMemberPQ(med.Public().(ed25519.PublicKey), mxpub, mMLKemPub, devicesec.Machine)
	if err != nil {
		t.Fatal(err)
	}
	mlkemPubs := map[string][]byte{phone.ID: pMLKemPub, mm.ID: mMLKemPub}
	secret2 := make([]byte, 32)
	secret2[0] = 2
	withMachine, err := deviceauth.BuildPairStatePQ(genesis, mm, mlkemPubs, secret, secret2, phoneEd, pMLDSASeed, now+1000)
	if err != nil {
		t.Fatal(err)
	}
	_, ced, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	cx, cxpub, err := deviceauth.NewXKey()
	if err != nil {
		t.Fatal(err)
	}
	cMLKemSeed, cMLKemPub, err := deviceauth.NewMLKEM768Key()
	if err != nil {
		t.Fatal(err)
	}
	cm, err := devicesec.NewMemberPQ(ced.Public().(ed25519.PublicKey), cxpub, cMLKemPub, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	mlkemPubs[cm.ID] = cMLKemPub
	secret3 := make([]byte, 32)
	secret3[0] = 3
	withClient, err := deviceauth.BuildPairStatePQ(withMachine, cm, mlkemPubs, secret2, secret3, phoneEd, pMLDSASeed, now+2000)
	if err != nil {
		t.Fatal(err)
	}
	states := []devicesec.State{genesis, withMachine, withClient}
	proofs := []*devicesec.RecoveryStatement{nil, nil, nil}
	lease, err := deviceauth.BuildLeasePQ(withClient, phoneEd, pMLDSASeed, withClient.Core.IssuedAt)
	if err != nil {
		t.Fatal(err)
	}
	machineEndpoint, err := deviceauth.InitEndpointPQ("", pin, states, proofs, mm.ID, med.Seed(), mx, mMLKemSeed, lease)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { machineEndpoint.Close() })
	clientEndpoint, err := deviceauth.InitEndpointPQ("", pin, states, proofs, cm.ID, ced.Seed(), cx, cMLKemSeed, lease)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { clientEndpoint.Close() })
	for _, f := range inspect {
		f(syntheticInspect{head: withClient, secret: secret3, ed: phoneEd, mldsaSeed: pMLDSASeed, mlkemPubs: mlkemPubs})
	}
	return &Client{DeviceID: cm.ID, endpoint: clientEndpoint, relayEpoch: "fixture-epoch"}, machineEndpoint, mm.ID
}

// A failed pull must not erase a local clock observation, even across reopen.
func TestSyncPersistsObservedTimeBeforeFailedFetch(t *testing.T) {
	client, _, _ := syntheticTerminalSecurity(t)
	defer client.endpoint.Close() // Close the file before t.TempDir cleanup, including on Windows.
	path := filepath.Join(t.TempDir(), "security.db")
	if err := client.endpoint.Save(path); err != nil {
		t.Fatal(err)
	}
	observed := uint64(time.Now().UnixMilli())
	var atFetch atomic.Uint64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stored, err := deviceauth.OpenEndpoint(path)
		if err != nil {
			t.Error(err)
			http.Error(w, "storage", 500)
			return
		}
		atFetch.Store(stored.Floor())
		stored.Close()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte(`{"code":"unavailable","message":"synthetic pull failure"}`))
	}))
	defer srv.Close()
	client.api = remoteagentv1connect.NewClientServiceClient(srv.Client(), srv.URL)
	if err := client.Sync(context.Background()); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("Sync = %v", err)
	}
	if atFetch.Load() < observed {
		t.Errorf("fetch began before time was persisted: floor=%d observed=%d", atFetch.Load(), observed)
	}
	if client.endpoint.Floor() < observed {
		t.Error("cached time floor did not advance")
	}
	reopened, err := deviceauth.OpenEndpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if reopened.Floor() < observed {
		t.Error("observed time was lost across reopen")
	}
}

func TestSyncRejectsNonProgressingServer(t *testing.T) {
	client, _, _ := syntheticTerminalSecurity(t)
	_, head, _ := client.endpoint.Snapshot()
	rawHead, err := head.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	mux := http.NewServeMux()
	path, handler := remoteagentv1connect.NewClientServiceHandler(&stubSecurityStatesHandler{
		fn: func(ctx context.Context, req *connect.Request[pb.GetSecurityStatesRequest]) (*connect.Response[pb.GetSecurityStatesResponse], error) {
			calls.Add(1)
			return connect.NewResponse(&pb.GetSecurityStatesResponse{
				HeadEpoch: head.Core.Epoch + 5,
				States:    []*pb.SecurityState{{State: rawHead}},
			}), nil
		},
	})
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client.api = remoteagentv1connect.NewClientServiceClient(srv.Client(), srv.URL)
	if err := client.Sync(context.Background()); !errors.Is(err, devicesec.ErrStale) {
		t.Fatalf("Sync on non-progressing server = %v, want ErrStale", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("Sync made %d RPCs on non-progressing response, want 1", calls.Load())
	}
}

func TestOpenContextHonorsCancellation(t *testing.T) {
	client, machine, machineID := syntheticTerminalSecurity(t)
	var called atomic.Int32
	mux := http.NewServeMux()
	path, handler := remoteagentv1connect.NewClientServiceHandler(&stubSecurityStatesHandler{
		fn: func(ctx context.Context, req *connect.Request[pb.GetSecurityStatesRequest]) (*connect.Response[pb.GetSecurityStatesResponse], error) {
			called.Add(1)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	client.api = remoteagentv1connect.NewClientServiceClient(srv.Client(), srv.URL)

	// Seal an envelope for a future unknown epoch so openEnvelope triggers Sync(ctx).
	seed := make([]byte, 32)
	wire, err := machine.Prepare(devicesec.Header{
		Purpose: devicesec.SessionKey,
		Kind:    3,
		Machine: machineID,
		Session: "session-ctx-cancel",
		Seq:     1,
	}, nil, seed)
	if err != nil {
		t.Fatal(err)
	}
	hdr, err := devicesec.ParseHeader(wire.Header)
	if err != nil {
		t.Fatal(err)
	}
	hdr.Epoch += 10
	wire.Header, err = hdr.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	env, err := deviceauth.Envelope(wire)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.OpenSessionContext(ctx, &pb.RemoteSession{
		MachineId: machineID,
		SessionId: "session-ctx-cancel",
		Key:       env,
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("OpenSessionContext with canceled ctx = %v, want context.Canceled", err)
	}
	if called.Load() != 0 {
		t.Fatalf("canceled ctx still dispatched %d RPCs", called.Load())
	}
}

type stubSecurityStatesHandler struct {
	remoteagentv1connect.UnimplementedClientServiceHandler
	fn func(context.Context, *connect.Request[pb.GetSecurityStatesRequest]) (*connect.Response[pb.GetSecurityStatesResponse], error)
}

func (s *stubSecurityStatesHandler) GetSecurityStates(ctx context.Context, req *connect.Request[pb.GetSecurityStatesRequest]) (*connect.Response[pb.GetSecurityStatesResponse], error) {
	return s.fn(ctx, req)
}

func testEpochHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(relayEpochHeader, "fixture-epoch")
		if r.URL.Path == "/healthz" {
			w.Write([]byte("ok"))
			return
		}
		next.ServeHTTP(w, r)
	})
}
