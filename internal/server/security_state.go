package server

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"math"
	"sync"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

// The server stores the authority-signed membership chain and enforces it on
// every authenticated call. It validates signatures and membership; it never
// sees a content key and cannot open an envelope.

const (
	maxSecurityStates     = 8
	maxSecurityBatchBytes = 3 << 20
)

var errNoSecurityChain = errors.New("account has no security domain yet")

type securityRow struct {
	epoch    uint64
	state    devicesec.State
	raw      []byte
	hash     devicesec.Hash
	recovery *devicesec.RecoveryStatement
	recRaw   []byte
}

// cachedSecurityHead holds the parsed current head of an account's security
// chain (or pinned == false when no genesis has been pinned yet).
// Callers must treat state, raw, and members as immutable.
type cachedSecurityHead struct {
	pinned  bool
	state   devicesec.State
	raw     []byte
	hash    devicesec.Hash
	members map[string]struct{}
	pqKeys  devicesec.ChainPQKeys
}

type securityHeadCache struct {
	mu      sync.RWMutex
	gen     uint64
	entries map[string]*cachedSecurityHead
}

func newSecurityHeadCache() *securityHeadCache {
	return &securityHeadCache{entries: make(map[string]*cachedSecurityHead)}
}

func (c *securityHeadCache) invalidate(acct string) {
	c.mu.Lock()
	c.gen++
	delete(c.entries, acct)
	c.mu.Unlock()
}

func (c *securityHeadCache) currentGen() uint64 {
	c.mu.RLock()
	g := c.gen
	c.mu.RUnlock()
	return g
}

func (c *securityHeadCache) setIfGen(acct string, expectedGen uint64, entry *cachedSecurityHead) {
	c.mu.Lock()
	if c.gen == expectedGen {
		c.gen++
		if c.entries == nil {
			c.entries = make(map[string]*cachedSecurityHead)
		}
		c.entries[acct] = entry
	} else {
		c.gen++
		delete(c.entries, acct)
	}
	c.mu.Unlock()
}

func (c *securityHeadCache) pqKeysForHash(acct string, headHash devicesec.Hash) (devicesec.ChainPQKeys, bool) {
	c.mu.RLock()
	e := c.entries[acct]
	c.mu.RUnlock()
	if e == nil || !e.pinned || e.hash != headHash {
		return devicesec.ChainPQKeys{}, false
	}
	if len(e.pqKeys.AuthorityPQPub) != devicesec.MLDSA65PublicKeySize || len(e.pqKeys.RecoveryPQPub) != devicesec.MLDSA65PublicKeySize {
		return devicesec.ChainPQKeys{}, false
	}
	return e.pqKeys.Clone(), true
}

func newCachedSecurityHead(s devicesec.State, raw []byte, hash devicesec.Hash, pqKeys devicesec.ChainPQKeys) *cachedSecurityHead {
	members := make(map[string]struct{}, len(s.Core.Members))
	for _, m := range s.Core.Members {
		members[m.ID] = struct{}{}
	}
	return &cachedSecurityHead{
		pinned:  true,
		state:   s,
		raw:     bytes.Clone(raw),
		hash:    hash,
		members: members,
		pqKeys:  pqKeys.Clone(),
	}
}

func (c *securityHeadCache) clear() {
	c.mu.Lock()
	c.gen++
	c.entries = make(map[string]*cachedSecurityHead)
	c.mu.Unlock()
}

// securityGenesis returns the pinned genesis bytes and parsed state.
func (t *tstore) securityGenesis(ctx context.Context) ([]byte, devicesec.State, error) {
	var raw []byte
	if err := t.reader.QueryRowContext(ctx, `SELECT security_genesis FROM accounts WHERE id = ?`, t.acct).Scan(&raw); err != nil {
		return nil, devicesec.State{}, err
	}
	if len(raw) == 0 {
		return nil, devicesec.State{}, errNoRows
	}
	s, err := devicesec.ParseState(raw)
	return raw, s, err
}

func resolveChainPQKeysTx(ctx context.Context, q querier, cache *securityHeadCache, acct string, head devicesec.State) (devicesec.ChainPQKeys, error) {
	if !head.Core.IsPQ() {
		return devicesec.ChainPQKeys{}, nil
	}
	if len(head.AuthorityPQPub) == devicesec.MLDSA65PublicKeySize && len(head.RecoveryPQPub) == devicesec.MLDSA65PublicKeySize {
		var keys devicesec.ChainPQKeys
		if err := keys.Advance(head); err != nil {
			return devicesec.ChainPQKeys{}, err
		}
		return keys, nil
	}
	if cache != nil {
		if headHash, err := head.Hash(); err == nil {
			if cached, ok := cache.pqKeysForHash(acct, headHash); ok {
				return cached, nil
			}
		}
	}
	var keys devicesec.ChainPQKeys
	tryCollect := func(s devicesec.State) {
		if len(keys.AuthorityPQPub) == 0 && len(s.AuthorityPQPub) == devicesec.MLDSA65PublicKeySize {
			if h, err := devicesec.PQPubHashMLDSA65(s.AuthorityPQPub); err == nil && h == head.Core.AuthorityPQHash {
				keys.AuthorityPQPub = bytes.Clone(s.AuthorityPQPub)
			}
		}
		if len(keys.RecoveryPQPub) == 0 && len(s.RecoveryPQPub) == devicesec.MLDSA65PublicKeySize {
			if h, err := devicesec.PQPubHashMLDSA65(s.RecoveryPQPub); err == nil && h == head.Core.RecoveryPQHash {
				keys.RecoveryPQPub = bytes.Clone(s.RecoveryPQPub)
			}
		}
	}
	haveBoth := func() bool {
		return len(keys.AuthorityPQPub) == devicesec.MLDSA65PublicKeySize && len(keys.RecoveryPQPub) == devicesec.MLDSA65PublicKeySize
	}
	tryCollect(head)
	if !haveBoth() && head.Core.Epoch > 1 {
		// Check epoch 1 first: most PQ chains never rotate authority or recovery
		// keys after genesis, avoiding a multi-row scan on cold cache.
		var genRaw []byte
		err := q.QueryRowContext(ctx, `SELECT state FROM security_states WHERE account_id = ? AND epoch = 1`, acct).Scan(&genRaw)
		if err == nil {
			if gen, perr := devicesec.ParseState(genRaw); perr == nil && gen.Core.IsPQ() {
				tryCollect(gen)
			}
		} else if !errors.Is(err, errNoRows) {
			return devicesec.ChainPQKeys{}, err
		}
	}
	if !haveBoth() && head.Core.Epoch > 1 {
		rows, err := q.QueryContext(ctx, `SELECT state FROM security_states WHERE account_id = ? AND epoch < ? ORDER BY epoch DESC`, acct, head.Core.Epoch)
		if err != nil {
			return devicesec.ChainPQKeys{}, err
		}
		defer rows.Close()
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				return devicesec.ChainPQKeys{}, err
			}
			s, err := devicesec.ParseState(raw)
			if err != nil {
				return devicesec.ChainPQKeys{}, err
			}
			if !s.Core.IsPQ() {
				break
			}
			tryCollect(s)
			if haveBoth() {
				break
			}
		}
		if err := rows.Err(); err != nil {
			return devicesec.ChainPQKeys{}, err
		}
	}
	if err := keys.Advance(head); err != nil {
		return devicesec.ChainPQKeys{}, err
	}
	return keys, nil
}

func (t *tstore) loadSecurityHeadEntry(ctx context.Context) (*cachedSecurityHead, error) {
	var raw []byte
	err := t.reader.QueryRowContext(ctx, `SELECT state FROM security_states WHERE account_id = ? ORDER BY epoch DESC LIMIT 1`, t.acct).Scan(&raw)
	if errors.Is(err, errNoRows) {
		return &cachedSecurityHead{pinned: false}, nil
	}
	if err != nil {
		return nil, err
	}
	s, err := devicesec.ParseState(raw)
	if err != nil {
		return nil, err
	}
	h, err := s.Hash()
	if err != nil {
		return nil, err
	}
	pqKeys, err := resolveChainPQKeysTx(ctx, t.reader, nil, t.acct, s)
	if err != nil {
		return nil, err
	}
	return newCachedSecurityHead(s, raw, h, pqKeys), nil
}

// securityHeadEntry returns the cached head entry for t.acct, loading via the
// read pool on cache miss. A generation counter prevents a racing miss from
// caching a stale snapshot after a concurrent write invalidation.
func (t *tstore) securityHeadEntry(ctx context.Context) (*cachedSecurityHead, error) {
	c := t.secHeads
	if c == nil {
		return t.loadSecurityHeadEntry(ctx)
	}
	c.mu.RLock()
	entry, ok := c.entries[t.acct]
	startGen := c.gen
	c.mu.RUnlock()
	if ok {
		return entry, nil
	}
	entry, err := t.loadSecurityHeadEntry(ctx)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.gen == startGen {
		if c.entries == nil {
			c.entries = make(map[string]*cachedSecurityHead)
		}
		c.entries[t.acct] = entry
	}
	c.mu.Unlock()
	return entry, nil
}

// securityHead returns the current head state and hash, or errNoRows.
func (t *tstore) securityHead(ctx context.Context) (devicesec.State, devicesec.Hash, error) {
	entry, err := t.securityHeadEntry(ctx)
	if err != nil {
		return devicesec.State{}, devicesec.Hash{}, err
	}
	if !entry.pinned {
		return devicesec.State{}, devicesec.Hash{}, errNoRows
	}
	return entry.state, entry.hash, nil
}

// securityStates returns rows after epoch, oldest first.
func (t *tstore) securityStates(ctx context.Context, after uint64, limit int) ([]securityRow, uint64, error) {
	rows, err := t.reader.QueryContext(ctx, `SELECT epoch, state, hash, recovery FROM security_states WHERE account_id = ? AND epoch > ? ORDER BY epoch LIMIT ?`, t.acct, after, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []securityRow
	for rows.Next() {
		var r securityRow
		var raw, hash, rec []byte
		if err := rows.Scan(&r.epoch, &raw, &hash, &rec); err != nil {
			return nil, 0, err
		}
		s, err := devicesec.ParseState(raw)
		if err != nil {
			return nil, 0, err
		}
		r.state, r.raw = s, raw
		copy(r.hash[:], hash)
		if len(rec) > 0 {
			st, err := devicesec.ParseRecoveryStatement(rec)
			if err != nil {
				return nil, 0, err
			}
			r.recovery, r.recRaw = &st, rec
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var head uint64
	if err := t.reader.QueryRowContext(ctx, `SELECT COALESCE(MAX(epoch), 0) FROM security_states WHERE account_id = ?`, t.acct).Scan(&head); err != nil {
		return nil, 0, err
	}
	return out, head, nil
}

// pinSecurityDomain is called by the new authority client while it creates
// the account. It verifies the genesis fully and stores the exact bytes.
func (c *clientService) PinSecurityDomain(ctx context.Context, req *connect.Request[pb.PinSecurityDomainRequest]) (*connect.Response[pb.PinSecurityDomainResponse], error) {
	d, err := clientFrom(ctx)
	if err != nil {
		return nil, err
	}
	raw := req.Msg.GenesisState
	if len(raw) == 0 || len(raw) > devicesec.MaxStateBytes {
		return nil, invalid("invalid security genesis")
	}
	state, err := devicesec.ParseState(raw)
	if err != nil || !state.Core.IsPQ() {
		return nil, invalid("invalid security genesis")
	}
	if now := nowMs(); state.Core.IssuedAt > uint64(now)+devicesec.MaxClockSkew {
		return nil, errClockAhead(connect.CodePermissionDenied, "the security genesis is from the future; check this device's clock", now)
	}
	pin, err := state.Pin()
	if err != nil || pin.VerifyGenesis(state) != nil || !state.HasFullGrants() || pin.Account != d.account {
		return nil, invalid("invalid security genesis")
	}
	m, ok := state.Core.Member(state.Core.AuthorityID)
	if !ok || state.Core.AuthorityID != d.id || m.Kind != devicesec.Client || len(state.Core.Members) != 1 || !bytes.Equal(m.EdPublic[:], d.publicKey) || state.Core.RecoveryEd == [32]byte{} {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("only the new authority client installs its genesis"))
	}
	t := c.s.tenantFrom(ctx)
	tx, err := t.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, internal(err)
	}
	defer tx.Rollback()
	var current []byte
	var offline int
	if err := tx.QueryRowContext(ctx, `SELECT security_genesis, offline_pin FROM accounts WHERE id = ?`, t.acct).Scan(&current, &offline); err != nil {
		return nil, internal(err)
	}
	if len(current) > 0 {
		if !bytes.Equal(current, raw) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("another security domain is pinned; manual setup is required"))
		}
	} else if offline != 0 {
		// Protocol 10 upgraded this account from layout 5. Old device tokens
		// may still exist, so letting any signed-in device pin over the
		// network would let one race the authority client; the operator pins the
		// exported genesis while the relay is stopped instead.
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("this account was upgraded from protocol 9: export the genesis and pin it on the relay offline, with the relay stopped"))
	} else if _, err := tx.ExecContext(ctx, `UPDATE accounts SET security_genesis = ?, recovery_ed = ? WHERE id = ?`, raw, state.Core.RecoveryEd[:], t.acct); err != nil {
		return nil, internal(err)
	}
	h, _ := state.Hash()
	if _, err := tx.ExecContext(ctx, `INSERT INTO security_states (account_id, epoch, state, hash) VALUES (?, 1, ?, ?) ON CONFLICT (account_id, epoch) DO NOTHING`, t.acct, raw, h[:]); err != nil {
		return nil, internal(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, internal(err)
	}
	t.store.invalidateSecurityHead()
	return connect.NewResponse(&pb.PinSecurityDomainResponse{}), nil
}

// PutSecurityState accepts a contiguous signed segment, validates every
// transition, stores it atomically and revokes removed devices.
func (c *clientService) PutSecurityState(ctx context.Context, req *connect.Request[pb.PutSecurityStateRequest]) (*connect.Response[pb.PutSecurityStateResponse], error) {
	if (len(req.Msg.States) == 0 && len(req.Msg.Lease) == 0) || len(req.Msg.States) > maxSecurityStates {
		return nil, invalid("at most %d states per upload", maxSecurityStates)
	}
	var size int
	for _, s := range req.Msg.States {
		size += len(s.State) + len(s.Recovery)
	}
	if size > maxSecurityBatchBytes {
		return nil, invalid("security chain segment too large")
	}
	t := c.s.tenantFrom(ctx)
	genesisRaw, _, err := t.store.securityGenesis(ctx)
	if errors.Is(err, errNoRows) {
		return nil, relayError(connect.CodeFailedPrecondition, errors.New("the security domain is not pinned yet"), pb.RelayErrorReason_RELAY_ERROR_REASON_NO_SECURITY_DOMAIN)
	}
	if err != nil {
		return nil, internal(err)
	}
	headEntry, err := t.store.securityHeadEntry(ctx)
	if err != nil {
		return nil, internal(err)
	}
	var head devicesec.State
	var pqKeys devicesec.ChainPQKeys
	if headEntry.pinned {
		head = headEntry.state
		pqKeys = headEntry.pqKeys.Clone()
	}

	var accepted []securityRow
	prev := head
	haveHead := head.Core.Epoch != 0
	for _, in := range req.Msg.States {
		s, err := devicesec.ParseState(in.State)
		if err != nil || !s.HasFullGrants() {
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("invalid security state"))
		}
		if now := nowMs(); s.Core.IssuedAt > uint64(now)+devicesec.MaxClockSkew {
			return nil, errClockAhead(connect.CodePermissionDenied, "the security state is from the future; check this device's clock", now)
		}
		raw := in.State
		var proof *devicesec.RecoveryStatement
		if len(in.Recovery) > 0 {
			// The 48-hour delay is enforced by the recovery service; letting a
			// current member publish a recovery transition here would bypass it.
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("recovery transitions must use the recovery service"))
		}
		h, err := s.Hash()
		if err != nil {
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("invalid security state"))
		}
		if s.Core.Epoch == 1 {
			if !bytes.Equal(raw, genesisRaw) {
				return nil, connect.NewError(connect.CodePermissionDenied, errors.New("the first state is not the pinned genesis"))
			}
		}
		if s.Core.Epoch <= prev.Core.Epoch && haveHead {
			// Already stored: byte-identical is a retry; anything else is a fork.
			var stored []byte
			if err := t.store.reader.QueryRowContext(ctx, `SELECT state FROM security_states WHERE account_id = ? AND epoch = ?`, t.acct, s.Core.Epoch).Scan(&stored); err != nil {
				return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("security chain gap"))
			}
			if !bytes.Equal(stored, raw) {
				return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("security chain fork"))
			}
			continue
		}
		if !haveHead && s.Core.Epoch != 1 {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("security chain must start at the genesis"))
		}
		if haveHead && s.Core.Epoch != prev.Core.Epoch+1 {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("security chain gap"))
		}
		if haveHead && headRetired(prev) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("account security state is still on retired v3; upgrade to PQ v4 on v0.118.x first"))
		}
		if !s.Core.IsPQ() {
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("security transition rejected"))
		}
		if haveHead {
			if err := devicesec.VerifyTransitionWithPQ(prev, s, proof, &pqKeys); err != nil {
				return nil, connect.NewError(connect.CodePermissionDenied, errors.New("security transition rejected"))
			}
		} else if s.Core.Epoch != 1 {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("security chain must start at the genesis"))
		} else if err := pqKeys.Advance(s); err != nil {
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("invalid security state"))
		}
		if s.Core.Epoch > devicesec.MaxStates {
			return nil, relayError(connect.CodeResourceExhausted, errors.New("security chain is full"), pb.RelayErrorReason_RELAY_ERROR_REASON_SECURITY_CHAIN_FULL)
		}
		accepted = append(accepted, securityRow{epoch: s.Core.Epoch, state: s, raw: raw, hash: h, recovery: proof, recRaw: in.Recovery})

		prev, haveHead = s, true
	}

	if len(req.Msg.Lease) > 0 {
		l, err := devicesec.ParseLease(req.Msg.Lease)
		if err != nil || l.ValidPQ(prev, pqKeys.AuthorityPQPub, uint64(nowMs())) != nil {
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("invalid head lease"))
		}
	}
	if len(accepted) == 0 {
		if len(req.Msg.Lease) > 0 {
			headEpoch, headRaw, err := t.store.putSecurityLease(ctx, req.Msg.Lease)
			if err != nil {
				return nil, err
			}
			return connect.NewResponse(&pb.PutSecurityStateResponse{HeadEpoch: headEpoch, Head: headRaw}), nil
		}
		if headEntry.pinned && len(headEntry.raw) > 0 {
			return connect.NewResponse(&pb.PutSecurityStateResponse{HeadEpoch: head.Core.Epoch, Head: headEntry.raw}), nil
		}
	}
	last, removed, err := t.store.commitSecurityStates(ctx, accepted)
	if err != nil {
		return nil, err
	}

	// Membership is committed: revoke live access before any fallible follow-up.
	for _, id := range removed {
		c.s.revokeStreams(id)
		t.hub.drop(id)
		c.s.pairing.cancelForDevice(t.acct, id)
		t.hub.broadcast(&pb.ServerFrame{Kind: &pb.ServerFrame_DeviceRemoved{DeviceRemoved: &pb.DeviceRemoved{DeviceId: id}}})
		slog.Info("device removed by a security state", "device", id)
	}

	if len(req.Msg.Lease) > 0 {
		if _, _, err := t.store.putSecurityLease(ctx, req.Msg.Lease); err != nil {
			return nil, err
		}
	}

	return connect.NewResponse(&pb.PutSecurityStateResponse{HeadEpoch: last.epoch, Head: last.raw}), nil
}

// commitSecurityStates applies the already validated upload in one transaction.
func (t *tstore) commitSecurityStates(ctx context.Context, accepted []securityRow) (securityRow, []string, error) {
	var startGen uint64
	if t.secHeads != nil {
		startGen = t.secHeads.currentGen()
	}
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return securityRow{}, nil, internal(err)
	}
	defer tx.Rollback()
	var last securityRow
	err = tx.QueryRowContext(ctx, `SELECT epoch,state FROM security_states WHERE account_id=? ORDER BY epoch DESC LIMIT 1`, t.acct).Scan(&last.epoch, &last.raw)
	if err != nil && !errors.Is(err, errNoRows) {
		return securityRow{}, nil, internal(err)
	}
	var pqKeys devicesec.ChainPQKeys
	if last.epoch > 0 {
		last.state, err = devicesec.ParseState(last.raw)
		if err != nil {
			return securityRow{}, nil, internal(err)
		}
		pqKeys, err = resolveChainPQKeysTx(ctx, tx, t.secHeads, t.acct, last.state)
		if err != nil {
			return securityRow{}, nil, internal(err)
		}
	}
	advanced := false
	var removed []string
	for _, r := range accepted {
		if r.epoch <= last.epoch {
			var stored []byte
			if err := tx.QueryRowContext(ctx, `SELECT state FROM security_states WHERE account_id=? AND epoch=?`, t.acct, r.epoch).Scan(&stored); err != nil || !bytes.Equal(stored, r.raw) {
				return securityRow{}, nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("security chain fork"))
			}
			continue
		}
		if r.epoch != last.epoch+1 {
			return securityRow{}, nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("security chain gap"))
		}
		if last.epoch > 0 {
			if err := devicesec.VerifyTransitionWithPQ(last.state, r.state, r.recovery, &pqKeys); err != nil {
				return securityRow{}, nil, connect.NewError(connect.CodePermissionDenied, errors.New("security transition rejected"))
			}
			for _, m := range last.state.Core.Members {
				if _, ok := r.state.Core.Member(m.ID); !ok {
					removed = append(removed, m.ID)
				}
			}
		} else if err := pqKeys.Advance(r.state); err != nil {
			return securityRow{}, nil, connect.NewError(connect.CodePermissionDenied, errors.New("security transition rejected"))
		}
		var rec []byte
		if r.recRaw != nil {
			rec = r.recRaw
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO security_states (account_id,epoch,state,hash,recovery) VALUES (?,?,?,?,?)`, t.acct, r.epoch, r.raw, r.hash[:], rec); err != nil {
			return securityRow{}, nil, internal(err)
		}
		last = r
		advanced = true
	}
	// A replay must not rotate the discovery key, veto recovery, remove
	// registrations, or broadcast deletion events against an unchanged head.
	if !advanced {
		return last, nil, nil
	}
	// Under diskLow, still allow emergency revocations (removing a member or
	// authority handoff) and recovery vetoes (while a pending recovery exists),
	// while refusing non-urgent chain growth.
	if t.isDiskLow() && len(removed) == 0 {
		var pendingRecovery bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM security_recovery WHERE account_id=? AND completed_ms=0 AND rejected_ms=0)`, t.acct).Scan(&pendingRecovery); err != nil {
			return securityRow{}, nil, internal(err)
		}
		if !pendingRecovery {
			return securityRow{}, nil, errFullReason("this relay is out of storage; try again later", pb.RelayErrorReason_RELAY_ERROR_REASON_RELAY_DISK_LOW)
		}
	}
	var chainBytes int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(LENGTH(state) + COALESCE(LENGTH(recovery), 0)), 0) FROM security_states WHERE account_id=?`, t.acct).Scan(&chainBytes); err != nil {
		return securityRow{}, nil, internal(err)
	}
	if chainBytes > maxRecoveryChainBytes {
		return securityRow{}, nil, relayError(connect.CodeResourceExhausted, errors.New("security chain is full"), pb.RelayErrorReason_RELAY_ERROR_REASON_SECURITY_CHAIN_FULL)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE accounts SET recovery_ed=? WHERE id=?`, last.state.Core.RecoveryEd[:], t.acct); err != nil {
		return securityRow{}, nil, internal(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE security_recovery SET rejected_ms=? WHERE account_id=? AND completed_ms=0 AND rejected_ms=0`, nowMs(), t.acct); err != nil {
		return securityRow{}, nil, internal(err)
	}
	for _, id := range removed {
		if _, err := removeDeviceTx(ctx, tx, t.acct, id); err != nil && !errors.Is(err, errNoRows) {
			return securityRow{}, nil, internal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return securityRow{}, nil, internal(err)
	}
	if t.secHeads != nil {
		t.secHeads.setIfGen(t.acct, startGen, newCachedSecurityHead(last.state, last.raw, last.hash, pqKeys))
	}
	if len(removed) > 0 {
		t.bumpAuthEpoch()
	}
	return last, removed, nil
}

// GetSecurityStates serves the chain to any current member, machine or client.
func (c *clientService) GetSecurityStates(ctx context.Context, req *connect.Request[pb.GetSecurityStatesRequest]) (*connect.Response[pb.GetSecurityStatesResponse], error) {
	if req.Msg.AfterEpoch > math.MaxInt64 {
		return nil, invalid("after_epoch out of range")
	}
	limit := int(req.Msg.Limit)
	if limit <= 0 {
		limit = maxSecurityStates
	}
	limit = min(limit, maxSecurityStates)
	t := c.s.tenantFrom(ctx)
	rows, head, err := t.store.securityStates(ctx, req.Msg.AfterEpoch, limit)
	if err != nil {
		return nil, internal(err)
	}
	out := &pb.GetSecurityStatesResponse{HeadEpoch: head}
	var lease []byte
	if err := t.store.reader.QueryRowContext(ctx, `SELECT certificate FROM security_leases WHERE account_id=?`, t.acct).Scan(&lease); err != nil && !errors.Is(err, errNoRows) {
		return nil, internal(err)
	}
	d := deviceFrom(ctx)
	var headEntry *cachedSecurityHead
	var headErr error
	if len(lease) > 0 || d != nil {
		headEntry, headErr = t.store.securityHeadEntry(ctx)
	}
	if len(lease) > 0 {
		if l, err := devicesec.ParseLease(lease); err == nil {
			if headErr != nil {
				return nil, internal(headErr)
			}
			if !headEntry.pinned {
				return nil, internal(errNoRows)
			}
			if headEntry.state.Core.IsPQ() && l.VerifyPQ(headEntry.state, headEntry.pqKeys.AuthorityPQPub) == nil {
				out.Lease = lease
			}
		}
	}
	// Trim PQ state grants to the caller's own single grant on every state it
	// is a member of: an offline daemon installing a batch must open its grant on
	// each new state it belongs to. Other members' grants are never returned
	// here; zero-grant trimming is only for pairing payloads and recovery context.
	callerID := ""
	if d != nil {
		callerID = d.id
	}
	for _, r := range rows {
		raw := r.raw
		if r.state.Core.IsPQ() {
			trimmed, merr := r.state.TrimGrants(callerID).MarshalBinary()
			if merr != nil {
				return nil, internal(merr)
			}
			raw = trimmed
		}
		out.States = append(out.States, &pb.SecurityState{State: raw, Recovery: r.recRaw})
	}
	// The authority client sees a pending recovery even without a push. The
	// unauthenticated recovery service no longer tells it: only a key bound
	// to the account may ask, and the authority client does not keep the recovery key.
	if d != nil && headErr == nil && headEntry.pinned && headEntry.state.Core.AuthorityID == d.id {
		var pending, ready int64
		if err := t.store.reader.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(ready_ms), 0) FROM security_recovery WHERE account_id = ? AND completed_ms = 0 AND rejected_ms = 0`, t.acct).Scan(&pending, &ready); err == nil && pending > 0 {
			out.RecoveryPending = true
			out.RecoveryReadyMs = uint64(max(ready, 0))
		}
	}
	return connect.NewResponse(out), nil
}

// authorizeDevice enforces the current head's member list on every
// authenticated call. Before a genesis exists only PinSecurityDomain is
// allowed, so a freshly registered device cannot use an account that the
// phone has not established yet.
func (s *Server) authorizeDevice(ctx context.Context, d *device, procedure string) error {
	t := s.store.tenant(d.account)
	entry, err := t.securityHeadEntry(ctx)
	if err != nil {
		return internal(err)
	}
	if !entry.pinned {
		if procedure == remoteagentv1connect.ClientServicePinSecurityDomainProcedure {
			return nil
		}
		return relayError(connect.CodePermissionDenied, errors.New("this account has no security domain yet; set it up in the app"), pb.RelayErrorReason_RELAY_ERROR_REASON_NO_SECURITY_DOMAIN)
	}
	if _, ok := entry.members[d.id]; !ok {
		return relayError(connect.CodePermissionDenied, errors.New("this device is not a current account member"), pb.RelayErrorReason_RELAY_ERROR_REASON_DEVICE_NOT_MEMBER)
	}
	return nil
}

// seedSecurityChains fills the epoch-1 row from a genesis pinned offline,
// validating it fully. A bad pin leaves the account without a chain, so every
// authenticated call for it is refused.
func (s *Server) seedSecurityChains(ctx context.Context) error {
	rows, err := s.store.db.QueryContext(ctx, `SELECT id, security_genesis FROM accounts WHERE security_genesis IS NOT NULL`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type entry struct {
		acct string
		raw  []byte
	}
	var entries []entry
	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.acct, &e.raw); err != nil {
			return err
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, e := range entries {
		if len(e.raw) == 0 {
			continue
		}
		st, err := devicesec.ParseState(e.raw)
		if err != nil {
			slog.Error("pinned security genesis is invalid", "account", e.acct)
			continue
		}
		pin, err := st.Pin()
		if err != nil || pin.VerifyGenesis(st) != nil || st.Core.Account != e.acct {
			slog.Error("pinned security genesis is invalid", "account", e.acct)
			continue
		}
		h, err := st.Hash()
		if err != nil {
			continue
		}
		var n int
		if err := s.store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM security_states WHERE account_id = ?`, e.acct).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		if _, err := s.store.db.ExecContext(ctx, `INSERT INTO security_states (account_id, epoch, state, hash) VALUES (?, 1, ?, ?)`, e.acct, e.raw, h[:]); err != nil {
			return err
		}
		if _, err := s.store.db.ExecContext(ctx, `UPDATE accounts SET recovery_ed = ? WHERE id = ?`, st.Core.RecoveryEd[:], e.acct); err != nil {
			return err
		}
		s.store.invalidateSecurityHead(e.acct)
	}
	return nil
}
