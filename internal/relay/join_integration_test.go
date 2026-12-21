package relay_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/Lewin671/remote-agent/internal/paths"
	"google.golang.org/protobuf/proto"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/e2e"
	"github.com/Lewin671/remote-agent/internal/relay"
	"github.com/Lewin671/remote-agent/internal/remoteclient"
	"github.com/Lewin671/remote-agent/internal/server"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

// TestJoinByPairingAgainstRealServer exercises the Go join path end to end:
// protocol-10 version checks, state upload before approval (the state must not
// cancel the pairing), chain verification and registration.
func TestJoinByPairingAgainstRealServer(t *testing.T)               { testJoinRegistration(t, false) }
func TestRefusedRegistrationCanBeDiscardedAndRepaired(t *testing.T) { testJoinRegistration(t, true) }
func testJoinRegistration(t *testing.T, refused bool) {
	t.Setenv("REMOTE_AGENT_HOME", t.TempDir())
	srv, err := server.New(server.Config{DBPath: filepath.Join(t.TempDir(), "ra.db"), SetupToken: "setup"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	var dropRegistration atomic.Bool
	dropRegistration.Store(true)
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/RegisterDevice") {
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
			var req pb.RegisterDeviceRequest
			var registration pb.DeviceRegistration
			_ = proto.Unmarshal(raw, &req)
			_ = proto.Unmarshal(req.Registration, &registration)
			if registration.Kind == pb.DeviceKind_DEVICE_KIND_MACHINE {
				files, _ := filepath.Glob(filepath.Join(paths.Dir(), "pair-admission-*.json"))
				durable := false
				for _, file := range files {
					b, _ := os.ReadFile(file)
					var admission struct {
						Request []byte
						Account *relay.Account
					}
					if json.Unmarshal(b, &admission) == nil && bytes.Equal(admission.Request, raw) && admission.Account != nil && admission.Account.DeviceID == e2e.DeviceID(registration.DevicePublicKey) {
						durable = true
					}
				}
				if !durable {
					t.Error("registration and replacement receipt were published before their durable admission record")
				}
				if refused {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"code":"permission_denied","message":"synthetic expired approval"}`))
					return
				}
				if dropRegistration.CompareAndSwap(true, false) {
					accepted := httptest.NewRecorder()
					srv.Handler().ServeHTTP(accepted, r)
					if accepted.Code != http.StatusOK {
						t.Errorf("registration failed before the synthetic lost response: %d", accepted.Code)
					}
					http.Error(w, "synthetic lost registration response", http.StatusServiceUnavailable)
					return
				}
			}
		}
		srv.Handler().ServeHTTP(w, r)
	}))
	defer httpSrv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	phone, err := remoteclient.NewAuthority(ctx, httpSrv.URL, "setup")
	if err != nil {
		t.Fatal(err)
	}
	phoneAPI := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, httpSrv.URL, connect.WithInterceptors(bearerFor(phone.Token)))
	pairingAPI := remoteagentv1connect.NewPairingServiceClient(http.DefaultClient, httpSrv.URL, connect.WithInterceptors(bearerFor(phone.Token)))
	key, err := e2e.NewPairKeyPQ()
	if err != nil {
		t.Fatal(err)
	}
	trust, err := devicesec.PairTrustDescriptor(phone.Pin, phone.Member.ID)
	if err != nil {
		t.Fatal(err)
	}
	var rI [32]byte
	rI[0] = 0x42
	commit := devicesec.PairPQCommit(key.Public(), trust, rI)
	created, err := pairingAPI.CreatePairing(ctx, connect.NewRequest(&pb.CreatePairingRequest{
		Commit:          commit,
		InitiatorPublic: key.Public(),
		Trust:           trust,
	}))
	if err != nil {
		t.Fatal(err)
	}
	joined := make(chan struct {
		acct *relay.Account
		err  error
	}, 1)
	go func() {
		a, err := relay.JoinByPairing(ctx, relay.PairLink{Code: created.Msg.Code, Commit: commit, Server: httpSrv.URL}, func([]string) bool { return true })
		joined <- struct {
			acct *relay.Account
			err  error
		}{a, err}
	}()

	var st *pb.GetPairingResponse
	deadline := time.Now().Add(10 * time.Second)
	for {
		res, err := pairingAPI.GetPairing(ctx, connect.NewRequest(&pb.GetPairingRequest{PairingId: created.Msg.PairingId}))
		if err != nil {
			t.Fatal(err)
		}
		st = res.Msg
		if st.State >= pb.PairingState_PAIRING_STATE_JOINED {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("joiner did not join")
		}
		time.Sleep(10 * time.Millisecond)
	}
	candidate, err := devicesec.NewMemberPQ(st.DevicePublicKey, st.DeviceHpkePublicKey, st.DeviceMlkemPublicKey, devicesec.Kind(st.JoinerKind))
	if err != nil {
		t.Fatal(err)
	}
	approval, approvalSig, approvalPQSig, err := e2e.NewPairApprovalPQ(phone.Pin.Account, created.Msg.PairingId, phone.Ed, phone.MLDSASeed, candidate.EdPublic[:], st.JoinerKind, time.Now().Add(time.Minute).UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	// The state upload happens before approval, as the design says. It must
	// not cancel the in-flight pairing.
	if _, err := phone.AddMember(ctx, candidate, st.DeviceMlkemPublicKey); err != nil {
		t.Fatal(err)
	}
	if _, err := pairingAPI.RevealPairing(ctx, connect.NewRequest(&pb.RevealPairingRequest{PairingId: created.Msg.PairingId, InitiatorNonce: rI[:]})); err != nil {
		t.Fatal(err)
	}
	info := devicesec.PairPQHPKEInfo(created.Msg.PairingId, commit, key.Public(), trust, int32(st.JoinerKind), st.DevicePublicKey, st.DeviceHpkePublicKey, st.DeviceMlkemPublicKey)
	ssI, err := key.Decapsulate(st.JoinerKemEnc, info)
	if err != nil {
		t.Fatal(err)
	}
	var rJ [32]byte
	copy(rJ[:], st.JoinerNonce)
	tr := devicesec.PairPQTranscript(created.Msg.PairingId, commit, key.Public(), trust, st.JoinerKemEnc, int32(st.JoinerKind), st.DevicePublicKey, st.DeviceHpkePublicKey, st.DeviceMlkemPublicKey)
	secrets, err := devicesec.DerivePQPairSecrets(ssI, tr, rI, rJ)
	if err != nil {
		t.Fatal(err)
	}
	var chain []*pb.SecurityState
	for i, s := range phone.States {
		raw, err := s.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		var proof []byte
		if phone.Proofs[i] != nil {
			proof, err = phone.Proofs[i].MarshalBinary()
			if err != nil {
				t.Fatal(err)
			}
		}
		chain = append(chain, &pb.SecurityState{State: raw, Recovery: proof})
	}
	lr, _ := phone.Lease.MarshalBinary()
	payload := &pb.PairingPayload{Lease: lr, Server: httpSrv.URL, Approval: approval, ApprovalSignature: approvalSig, ApprovalPqSignature: approvalPQSig, SecurityStates: chain, AccountPublicKey: phone.AccountPublicKey}
	env, err := e2e.SealMessage(secrets.Key, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, RequestId: created.Msg.PairingId, Sender: phone.Member.ID}, payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pairingAPI.ApprovePairing(ctx, connect.NewRequest(&pb.ApprovePairingRequest{PairingId: created.Msg.PairingId, Payload: env, Approval: approval, ApprovalSignature: approvalSig, ApprovalPqSignature: approvalPQSig})); err != nil {
		t.Fatal(err)
	}
	res := <-joined
	if res.err == nil {
		t.Fatal("the committed registration's response was not lost")
	}
	if refused {
		if err := relay.ResumeRegistration(ctx); !errors.Is(err, relay.ErrRegistrationRefused) {
			t.Fatalf("refusal must name its recovery action: %v", err)
		}
		if err := relay.DiscardRegistration(); err != nil {
			t.Fatal(err)
		}
		pending, _ := filepath.Glob(filepath.Join(paths.Dir(), "pair-admission-*.json"))
		if len(pending) != 0 {
			t.Fatal("discard left a startup retry slot")
		}
		owned, _ := filepath.Glob(filepath.Join(paths.Dir(), "pair-owned-*.json"))
		if len(owned) != 1 {
			t.Fatal("discard lost signed archive ownership receipt")
		}
		if err := relay.ResumeRegistration(ctx); err != nil {
			t.Fatal(err)
		}
		_, err := relay.JoinByPairing(ctx, relay.PairLink{Server: httpSrv.URL, Code: "00000000"}, func([]string) bool { return false })
		if errors.Is(err, relay.ErrRegistrationRefused) {
			t.Fatal("new pairing still blocked by refused slot")
		}
		return
	}
	// Simulate interruption after the private intent committed but before
	// account/security installation. Startup must need neither a SAS nor the link.
	if res.acct != nil {
		t.Fatal("failed join returned account")
	}
	file := filepath.Join(paths.Dir(), "security-v4.db")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(file + "-wal")
	_ = os.Remove(file + "-shm")
	if err := relay.ResumeRegistration(ctx); err != nil {
		t.Fatal(err)
	}
	resumed, err := relay.LoadAccount()
	if err != nil {
		t.Fatal(err)
	}
	res.acct = resumed

	if res.acct.DeviceID != candidate.ID || res.acct.Security == nil || res.acct.Security.Pin != phone.Pin {
		t.Fatalf("joined %+v", res.acct)
	}
	// The new member is in the head and can authenticate.
	if _, err := phoneAPI.GetSecurityStates(ctx, connect.NewRequest(&pb.GetSecurityStatesRequest{})); err != nil {
		t.Fatal(err)
	}
}

func bearerFor(token string) connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			req.Header().Set("Authorization", "Bearer "+token)
			return next(ctx, req)
		}
	}
}
