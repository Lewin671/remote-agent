package server

import (
	"context"
	"crypto/ed25519"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

func TestRetiredAccountsAreThoseTheServerRefusesToContinue(t *testing.T) {
	ts, head, _, _ := recoveryFixture(t)
	current, err := head.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(nil)
	_, xpub, _ := deviceauth.NewXKey()
	m, err := devicesec.NewMember(pub, xpub, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	v3, err := buildHistoricalV3State(t, devicesec.Core{
		Version: devicesec.StateVersionV3, Account: strings.Repeat("0a", 16), Domain: devicesec.Digest("test/domain", []byte("retired")),
		Epoch: 1, ContentEpoch: 1, IssuedAt: uint64(time.Now().UnixMilli()), AuthorityID: m.ID, RecoveryEd: newRecoveryKeyPQ(t, 0x44).edPub, Members: []devicesec.Member{m},
	}, make([]byte, 32), nil, priv).MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	// "upgraded" left the old format behind, so only its history holds it.
	for _, r := range []struct {
		account string
		epoch   int
		state   []byte
	}{{"old", 1, v3}, {"unreadable", 1, []byte("x")}, {"upgraded", 1, v3}, {"upgraded", 2, current}} {
		if _, err := ts.srv.store.db.Exec(`INSERT INTO security_states (account_id, epoch, state, hash) VALUES (?, ?, ?, x'00')`, r.account, r.epoch, r.state); err != nil {
			t.Fatal(err)
		}
	}
	got, err := (&Admin{st: ts.srv.store}).RetiredAccounts(context.Background())
	if err != nil || !slices.Equal(got, []string{"old", "unreadable"}) {
		t.Fatalf("retired = %q, %v", got, err)
	}
}
