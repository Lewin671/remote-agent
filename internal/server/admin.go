package server

import (
	"context"
	"errors"
	"time"

	"github.com/Lewin671/remote-agent/shared/devicesec"
)

// Admin is the operator's access to the accounts of a relay, for the
// admin command. It opens the relay's database directly, next to the
// running server: SQLite serializes their writes, and the server ends the
// streams of a suspended or deleted account within its sweep interval.
type Admin struct{ st *store }

// AccountInfo describes an account for the operator; it holds nothing
// that the server does not see anyway.
type AccountInfo struct {
	ID         string
	Plan       string
	Suspended  bool
	Created    time.Time
	LastActive time.Time
	Devices    int
	Machines   int
	Sessions   int
	EventBytes int64
	ImageBytes int64
}

// ErrNoAccount means no account has the ID given.
var ErrNoAccount = errors.New("no such account")

// OpenAdmin opens the database of a relay without acquiring a write lock when
// the schema is already at schemaVersion.
func OpenAdmin(dbPath string) (*Admin, error) {
	st, err := openStoreMode(dbPath, true)
	if err != nil {
		return nil, err
	}
	return &Admin{st: st}, nil
}

func (a *Admin) Close() error { return a.st.Close() }

// Accounts lists every account, the oldest first.
func (a *Admin) Accounts(ctx context.Context) ([]AccountInfo, error) {
	rows, err := a.st.accounts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]AccountInfo, 0, len(rows))
	for _, r := range rows {
		u, err := a.st.tenant(r.id).usage(ctx)
		if err != nil {
			return nil, err
		}
		out = append(out, AccountInfo{
			ID: r.id, Plan: r.plan, Suspended: r.status != accountActive,
			Created: time.UnixMilli(r.createdMs), LastActive: time.UnixMilli(r.lastActive),
			Devices: u.devices, Machines: u.machines, Sessions: u.sessions, EventBytes: u.eventBytes, ImageBytes: u.imageBytes,
		})
	}
	return out, nil
}

// headRetired reports whether this version refuses to continue the account
// chain that ends in head, so the account can no longer publish or renew.
// RetiredAccounts asks the same question before a deployment.
func headRetired(head devicesec.State) bool { return !head.Core.IsPQ() }

// RetiredAccounts lists the accounts whose current security state this version
// no longer accepts, including any it cannot read. A deployment compares the
// answers of the running and the next version, so that dropping an old format
// never strands an account that still uses it.
func (a *Admin) RetiredAccounts(ctx context.Context) ([]string, error) {
	rows, err := a.st.reader.QueryContext(ctx, `SELECT account_id, state FROM security_states s
		WHERE epoch = (SELECT MAX(epoch) FROM security_states WHERE account_id = s.account_id) ORDER BY account_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		if head, err := devicesec.ParseState(raw); err != nil || headRetired(head) {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

// SetSuspended suspends or resumes an account: a suspended account's
// devices cannot log in or register, and what it stored is kept.
func (a *Admin) SetSuspended(ctx context.Context, id string, suspended bool) error {
	status := accountActive
	if suspended {
		status = accountSuspended
	}
	if err := a.st.setAccountStatus(ctx, id, status); errors.Is(err, errNoRows) {
		return ErrNoAccount
	} else {
		return err
	}
}

// SetPlan moves an account to another plan.
func (a *Admin) SetPlan(ctx context.Context, id, plan string) error {
	if _, ok := plans[plan]; !ok {
		return errors.New("unknown plan; use owner or trial")
	}
	res, err := a.st.db.ExecContext(ctx, `UPDATE accounts SET plan = ? WHERE id = ?`, plan, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoAccount
	}
	return nil
}

// Delete deletes an account and everything the relay stores for it.
func (a *Admin) Delete(ctx context.Context, id string) error {
	if err := a.st.deleteAccount(ctx, id); errors.Is(err, errNoRows) {
		return ErrNoAccount
	} else {
		return err
	}
}
