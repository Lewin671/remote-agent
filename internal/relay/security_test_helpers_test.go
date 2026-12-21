package relay

import (
	"context"
	"crypto/ed25519"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/internal/e2e"
	"github.com/Lewin671/remote-agent/internal/transport"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/peerwire"
	"google.golang.org/protobuf/proto"
)

// testSecurityKeys is the fixture chain's material a test needs to build a
// further signed state.
type testSecurityKeys struct {
	x                 []byte
	mlkemSeed         []byte
	mlkemPub          []byte
	phone             ed25519.PrivateKey
	phoneX            []byte
	phoneMLKemSeed    []byte
	phoneMLKemPub     []byte
	phoneMLDSASeed    []byte
	phoneMLDSAPub     []byte
	recovery          ed25519.PrivateKey
	recoveryMLDSASeed []byte
	recoveryMLDSAPub  []byte
	mlkemPubs         map[string][]byte
	machine           devicesec.Member
	secret            []byte
	states            []devicesec.State
}

func (k *testSecurityKeys) peerPSK(t *testing.T, head devicesec.State, secret []byte) []byte {
	t.Helper()
	h, err := head.Hash()
	if err != nil {
		t.Fatal(err)
	}
	psk, err := peerwire.DerivePeerPSK(secret, head.Core.Domain, h)
	if err != nil {
		t.Fatal(err)
	}
	return psk
}

// initializeTestSecurity gives the test conn a local PQ v4 chain with a phone
// authority and this machine as a member.
func initializeTestSecurity(t *testing.T, c *conn) {
	initializeTestSecurityKeys(t, c)
}

func initializeTestSecurityKeys(t *testing.T, c *conn) *testSecurityKeys {
	t.Helper()
	_, phoneEd, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	phoneX, phoneXPub, err := deviceauth.NewXKey()
	if err != nil {
		t.Fatal(err)
	}
	phoneMLKemSeed, phoneMLKemPub, err := deviceauth.NewMLKEM768Key()
	if err != nil {
		t.Fatal(err)
	}
	phoneMLDSASeed, phoneMLDSAPub, err := deviceauth.NewMLDSA65Key()
	if err != nil {
		t.Fatal(err)
	}
	phone, err := devicesec.NewMemberPQ(phoneEd.Public().(ed25519.PublicKey), phoneXPub, phoneMLKemPub, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	_, ed, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	x, xpub, err := deviceauth.NewXKey()
	if err != nil {
		t.Fatal(err)
	}
	mlkemSeed, mlkemPub, err := deviceauth.NewMLKEM768Key()
	if err != nil {
		t.Fatal(err)
	}
	machine, err := devicesec.NewMemberPQ(ed.Public().(ed25519.PublicKey), xpub, mlkemPub, devicesec.Machine)
	if err != nil {
		t.Fatal(err)
	}
	_, rec, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	recMLDSASeed, recMLDSAPub, err := deviceauth.NewMLDSA65Key()
	if err != nil {
		t.Fatal(err)
	}
	var recPub [32]byte
	copy(recPub[:], rec.Public().(ed25519.PublicKey))
	secret1 := make([]byte, 32)
	secret1[0] = 1
	var domain devicesec.Hash
	domain[0] = 1
	now := uint64(time.Now().UnixMilli())
	genesis, err := deviceauth.BuildGenesisPQ("0123456789abcdef0123456789abcdef", domain, phone, phoneMLKemPub, recPub, recMLDSAPub, secret1, phoneEd, phoneMLDSASeed, phoneMLDSAPub, now)
	if err != nil {
		t.Fatal(err)
	}
	mlkemPubs := map[string][]byte{phone.ID: phoneMLKemPub, machine.ID: mlkemPub}
	secret2 := make([]byte, 32)
	secret2[0] = 2
	withMachine, err := deviceauth.BuildPairStatePQ(genesis, machine, mlkemPubs, secret1, secret2, phoneEd, phoneMLDSASeed, now+1000)
	if err != nil {
		t.Fatal(err)
	}
	pin, _ := genesis.Pin()
	states := []devicesec.State{genesis, withMachine}
	lease, err := deviceauth.BuildLeasePQ(withMachine, phoneEd, phoneMLDSASeed, withMachine.Core.IssuedAt)
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := deviceauth.InitEndpointPQ("", pin, states, []*devicesec.RecoveryStatement{nil, nil}, machine.ID, ed.Seed(), x, mlkemSeed, lease)
	if err != nil {
		t.Fatal(err)
	}
	if c.acct == nil {
		c.acct = &Account{}
	}
	c.acct.DeviceID = machine.ID
	c.acct.DeviceSeed = ed.Seed()
	c.security = &securitySession{endpoint: endpoint, syncNow: make(chan struct{}, 1)}
	t.Cleanup(func() { endpoint.Close() })
	return &testSecurityKeys{
		x: x, mlkemSeed: mlkemSeed, mlkemPub: mlkemPub,
		phone: phoneEd, phoneX: phoneX, phoneMLKemSeed: phoneMLKemSeed, phoneMLKemPub: phoneMLKemPub,
		phoneMLDSASeed: phoneMLDSASeed, phoneMLDSAPub: phoneMLDSAPub,
		recovery: rec, recoveryMLDSASeed: recMLDSASeed, recoveryMLDSAPub: recMLDSAPub,
		mlkemPubs: mlkemPubs, machine: machine, secret: secret2, states: states,
	}
}

func openTestSecureMessage(c *conn, seed []byte, env *pb.Envelope, want *pb.Header, m proto.Message) (*pb.Header, error) {
	w, err := deviceauth.FromEnvelope(env)
	if err != nil {
		return nil, err
	}
	h, plain, err := c.security.endpoint.Open(w, seed, true, uint64(time.Now().UnixMilli()))
	if err != nil {
		return nil, err
	}
	if err = e2e.Expect(deviceauth.Projection(h), want); err != nil {
		return nil, err
	}
	plain, err = deviceauth.Unpack(h, plain)
	if err != nil {
		return nil, err
	}
	return deviceauth.Projection(h), proto.Unmarshal(plain, m)
}

func testEndpoint(t *testing.T, r *Relay) *endpoint {
	t.Helper()
	if r == nil {
		r = New(nil)
	}
	link := transport.NewLink(context.Background())
	t.Cleanup(link.Close)
	publisher := &conn{r: r, lifetime: link.Context()}
	return &endpoint{r: r, lifetime: link.Context(), link: link, sessionKey: publisher.sessionKey}
}

func initializeEndpointSecurityKeys(t *testing.T, e *endpoint) *testSecurityKeys {
	t.Helper()
	c := &conn{r: e.r, acct: e.acct, lifetime: e.lifetime}
	keys := initializeTestSecurityKeys(t, c)
	e.acct = c.acct
	e.security = c.security
	e.sessionKey = c.sessionKey
	return keys
}
