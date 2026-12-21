package relay

import (
	"testing"

	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

func TestAccountStatusReportsInstalledLease(t *testing.T) {
	t.Setenv("REMOTE_AGENT_HOME", t.TempDir())
	c := &conn{}
	keys := initializeTestSecurityKeys(t, c)
	pin, head, id := c.security.endpoint.Snapshot()
	cert, err := deviceauth.BuildLeasePQ(head, keys.phone, keys.phoneMLDSASeed, head.Core.IssuedAt)
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := deviceauth.InitEndpointPQ(securityPath(), pin, keys.states, []*devicesec.RecoveryStatement{nil, nil}, id, c.acct.DeviceSeed, keys.x, keys.mlkemSeed, cert)
	if err != nil {
		t.Fatal(err)
	}
	endpoint.Close()
	c.acct.Security = &SecurityConfig{Pin: pin, XPrivate: keys.x, MLKemSeed: keys.mlkemSeed}
	st, err := AccountStatusInfo(c.acct)
	if err != nil {
		t.Fatal(err)
	}
	if st.NotAfter != cert.NotAfter {
		t.Fatalf("lease expiration=%d want %d", st.NotAfter, cert.NotAfter)
	}
}
