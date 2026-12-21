package deviceauth

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/Lewin671/remote-agent/shared/devicesec"
)

// TestFutureStateIsAClockError covers a state issued by a device whose clock
// is ahead: the endpoint must say the clock is wrong, not that the chain is
// merely behind, so a daemon or client can warn about it.
func TestFutureStateIsAClockError(t *testing.T) {
	now := uint64(time.Now().UnixMilli())
	phone, phoneEd, phoneX := testMember(t, 0x11, devicesec.Client)
	var recoveryPub [32]byte
	recoveryPub[0] = 0x22
	secret := bytes.Repeat([]byte{0x33}, 32)
	g, err := testBuildGenesis("0123456789abcdef0123456789abcdef", devicesec.Digest("test/domain", []byte("clock")), phone, recoveryPub, secret, phoneEd, now)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := g.Pin()
	if err != nil {
		t.Fatal(err)
	}
	ep, err := initTestEndpoint("", pin, []devicesec.State{g}, []*devicesec.RecoveryStatement{nil}, phone.ID, phoneEd.Seed(), phoneX)
	if err != nil {
		t.Fatal(err)
	}
	defer ep.Close()
	future, err := rotateForTest(g, secret, phoneEd, now+10*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	if err := ep.Install([]devicesec.State{future}, []*devicesec.RecoveryStatement{nil}); !errors.Is(err, devicesec.ErrClock) {
		t.Fatalf("future state install = %v, want ErrClock", err)
	}
}
