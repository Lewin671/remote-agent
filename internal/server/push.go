package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/i18n"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	webpush "github.com/SherClockHolmes/webpush-go"
	"google.golang.org/protobuf/proto"
)

// Push. Daemons say that something happened in a session; the server
// sends every subscribed client a notification. FCM and scheduled Web Push
// targets also get the daemon's signed, encrypted NotifyContent, passed through
// as it is. All other Web Push kinds carry only generic text (scope §4).
// Either push service can read the payload's session ID, which the server
// sees anyway.

const pushSchema = `
CREATE TABLE IF NOT EXISTS kv (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS push_subs (
	device_id TEXT PRIMARY KEY,
	account_id TEXT NOT NULL,
	subscription TEXT NOT NULL,
	kinds INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS push_subs_account ON push_subs (account_id);
CREATE TABLE IF NOT EXISTS fcm_targets (
	device_id TEXT PRIMARY KEY,
	account_id TEXT NOT NULL,
	token TEXT NOT NULL,
	kinds INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS fcm_targets_account ON fcm_targets (account_id);
`

// pushCoalesce drops repeated notifications of one kind for a session.
const pushCoalesce = 15 * time.Second

// pushDedupe is how long a dedupe key, such as an approval ID, is
// remembered: longer than any approval waits.
const pushDedupe = time.Hour

// Bound both retained dedupe state and asynchronous network deliveries,
// for the relay and for each account, so that one account cannot take
// the others' notifications.
const (
	maxPushRecent            = 4096
	maxAccountPushRecent     = 256
	maxPushDeliveries        = 256
	maxAccountPushDeliveries = 64

	// Dedicated capacity for NOTIFY_KIND_SECURITY so regular Notify traffic or
	// slow push endpoints cannot starve takeover alerts.
	maxSecurityPushRecent            = 512
	maxAccountSecurityPushRecent     = 16
	maxSecurityPushDeliveries        = 32
	maxAccountSecurityPushDeliveries = 4
)

var (
	errPushBusy        = errors.New("push capacity exhausted; try again later")
	errPushTargetOwned = errors.New("push target belongs to another device")
)

type pushInvalidError struct{ msg string }

func (e pushInvalidError) Error() string { return e.msg }

func pushTargetError(err error) error {
	var inv pushInvalidError
	switch {
	case errors.Is(err, errPushTargetOwned):
		return connect.NewError(connect.CodePermissionDenied, err)
	case errors.Is(err, errNoRows):
		return connect.NewError(connect.CodePermissionDenied, errDeviceRevoked)
	case errors.As(err, &inv) || errors.Is(err, errPushEndpoint):
		return invalid("%s", err.Error())
	default:
		return internal(err)
	}
}

// Retained keys have a fixed size even when a peer supplies a very long
// session identifier. JSON framing also keeps the fields unambiguous.
func pushRecentKey(acct, sessionID string, kind pb.NotifyKind, dedupeKey string) string {
	b, _ := json.Marshal([]string{acct, sessionID, kind.String(), dedupeKey})
	sum := sha256.Sum256(b)
	key := hex.EncodeToString(sum[:])
	if dedupeKey != "" {
		key = "d/" + key
	}
	return key
}

// Keep kind last for service-worker classification. Scheduled display identity
// uses the same public event key as delivery deduplication, never a task/run ID.
func pushNotificationTag(sessionID string, kind pb.NotifyKind, eventKey string, machineID ...string) string {
	if kind == pb.NotifyKind_NOTIFY_KIND_MACHINE_DISK && len(machineID) > 0 {
		return machineID[0] + "/" + kind.String()
	}
	if kind == pb.NotifyKind_NOTIFY_KIND_SCHEDULED {
		return sessionID + "/" + eventKey + "/" + kind.String()
	}
	return sessionID + "/" + kind.String()
}

type pushRecentNode struct {
	key        string
	dedupe     bool
	prev, next *pushRecentNode
}

type pushRecentList struct {
	head, tail *pushRecentNode
}

func (l *pushRecentList) pushBack(n *pushRecentNode) {
	n.prev = l.tail
	n.next = nil
	if l.tail != nil {
		l.tail.next = n
	} else {
		l.head = n
	}
	l.tail = n
}

func (l *pushRecentList) remove(n *pushRecentNode) {
	if n.prev != nil {
		n.prev.next = n.next
	} else if l.head == n {
		l.head = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	} else if l.tail == n {
		l.tail = n.prev
	}
	n.prev, n.next = nil, nil
}

// pushBucket holds independent dedupe and in-flight delivery accounting for a
// traffic class (currently used to isolate NOTIFY_KIND_SECURITY).
type pushBucket struct {
	recent          map[string]pushRecent
	recentNodes     map[string]*pushRecentNode
	recentByAccount map[string]int
	coalesceQueue   pushRecentList
	dedupeQueue     pushRecentList
	busy            map[string]int
	deliveries      chan struct{}
	maxRecent       int
	maxAcctRecent   int
	maxAcctDelivery int
}

func newPushBucket(maxRecent, maxAcctRecent, maxDeliveries, maxAcctDelivery int) *pushBucket {
	return &pushBucket{
		recent:          map[string]pushRecent{},
		recentNodes:     map[string]*pushRecentNode{},
		recentByAccount: map[string]int{},
		busy:            map[string]int{},
		deliveries:      make(chan struct{}, maxDeliveries),
		maxRecent:       maxRecent,
		maxAcctRecent:   maxAcctRecent,
		maxAcctDelivery: maxAcctDelivery,
	}
}

func (b *pushBucket) deleteRecentLocked(key string) {
	if r, ok := b.recent[key]; ok {
		delete(b.recent, key)
		if b.recentByAccount[r.acct]--; b.recentByAccount[r.acct] <= 0 {
			delete(b.recentByAccount, r.acct)
		}
	}
	if node, ok := b.recentNodes[key]; ok {
		if node.dedupe {
			b.dedupeQueue.remove(node)
		} else {
			b.coalesceQueue.remove(node)
		}
		delete(b.recentNodes, key)
	}
}

func (b *pushBucket) sweepRecentQueueLocked(q *pushRecentList, ttl time.Duration, now time.Time) {
	for q.head != nil {
		k := q.head.key
		r, ok := b.recent[k]
		if !ok {
			node := q.head
			q.remove(node)
			delete(b.recentNodes, k)
			continue
		}
		if now.Sub(r.at) < ttl {
			break
		}
		b.deleteRecentLocked(k)
	}
}

func (b *pushBucket) sweepRecentLocked(now time.Time) {
	b.sweepRecentQueueLocked(&b.coalesceQueue, pushCoalesce, now)
	b.sweepRecentQueueLocked(&b.dedupeQueue, pushDedupe, now)
}

func (b *pushBucket) recordRecentLocked(key, acct string, at time.Time) {
	if _, ok := b.recent[key]; ok {
		b.deleteRecentLocked(key)
	}
	b.recent[key] = pushRecent{acct: acct, at: at}
	b.recentByAccount[acct]++
	dedupe := strings.HasPrefix(key, "d/")
	node := &pushRecentNode{key: key, dedupe: dedupe}
	if dedupe {
		b.dedupeQueue.pushBack(node)
	} else {
		b.coalesceQueue.pushBack(node)
	}
	b.recentNodes[key] = node
}

// pusher sends the notifications of every account. Its VAPID keys and
// clients identify the relay, not an account; what it reads and deletes
// is the targets of the account it notifies.
type pusher struct {
	s               *Server
	mu              sync.Mutex
	pub, priv       string
	recent          map[string]pushRecent
	recentNodes     map[string]*pushRecentNode
	recentByAccount map[string]int
	coalesceQueue   pushRecentList
	dedupeQueue     pushRecentList
	// busy counts the deliveries in flight by account.
	busy       map[string]int
	subscriber string
	client     *http.Client
	fcm        *fcm // nil when not configured
	deliveries chan struct{}
	security   *pushBucket
}

func newPusher(s *Server) (*pusher, error) {
	p := &pusher{
		s: s, recent: map[string]pushRecent{}, recentNodes: map[string]*pushRecentNode{}, recentByAccount: map[string]int{},
		busy: map[string]int{}, subscriber: "https://github.com/Lewin671/remote-agent", client: newPushHTTPClient(),
		deliveries: make(chan struct{}, maxPushDeliveries),
		security:   newPushBucket(maxSecurityPushRecent, maxAccountSecurityPushRecent, maxSecurityPushDeliveries, maxAccountSecurityPushDeliveries),
	}
	if s.cfg.FCMServiceAccount != "" {
		f, err := loadFCM(s.cfg.FCMServiceAccount)
		if err != nil {
			return nil, err
		}
		f.baseCtx = s.ctx
		f.startWorker = s.startWorker
		p.fcm = f
		slog.Info("fcm enabled", "project", f.projectID)
	}
	db := s.store.db
	err := db.QueryRow(`SELECT value FROM kv WHERE key = 'vapid_public'`).Scan(&p.pub)
	if err == nil {
		err = db.QueryRow(`SELECT value FROM kv WHERE key = 'vapid_private'`).Scan(&p.priv)
	}
	if errors.Is(err, sql.ErrNoRows) {
		if p.priv, p.pub, err = webpush.GenerateVAPIDKeys(); err != nil {
			return nil, err
		}
		if _, err := db.Exec(`INSERT INTO kv (key, value) VALUES ('vapid_public', ?), ('vapid_private', ?)`, p.pub, p.priv); err != nil {
			return nil, err
		}
		return p, nil
	}
	return p, err
}

func kindBit(k pb.NotifyKind) int {
	switch k {
	case pb.NotifyKind_NOTIFY_KIND_ATTENTION, pb.NotifyKind_NOTIFY_KIND_TURN_ENDED, pb.NotifyKind_NOTIFY_KIND_SECURITY, pb.NotifyKind_NOTIFY_KIND_SCHEDULED, pb.NotifyKind_NOTIFY_KIND_MACHINE_DISK:
		return 1 << int(k)
	default:
		return 0
	}
}

func validNotifyKinds(kinds []pb.NotifyKind) bool {
	for _, k := range kinds {
		if kindBit(k) == 0 {
			return false
		}
	}
	return true
}

type pushRecent struct {
	acct string
	at   time.Time
}

func isAccountAuthorityTx(ctx context.Context, tx *sql.Tx, accountID, deviceID string) (bool, error) {
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT state FROM security_states WHERE account_id = ? ORDER BY epoch DESC LIMIT 1`, accountID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	s, err := devicesec.ParseState(raw)
	if err != nil {
		return false, err
	}
	return s.Core.AuthorityID == deviceID, nil
}

func (p *pusher) subscribe(ctx context.Context, t *tstore, deviceID, sub string, kinds []pb.NotifyKind) error {
	if !validNotifyKinds(kinds) {
		return pushInvalidError{msg: "unknown notification kind"}
	}
	if sub == "" {
		_, err := t.db.ExecContext(ctx, `DELETE FROM push_subs WHERE account_id = ? AND device_id = ?`, t.acct, deviceID)
		return err
	}
	var s webpush.Subscription
	if err := json.Unmarshal([]byte(sub), &s); err != nil || s.Endpoint == "" || s.Keys.P256dh == "" || s.Keys.Auth == "" {
		return pushInvalidError{msg: "malformed push subscription"}
	}
	if err := validatePushEndpoint(s.Endpoint); err != nil {
		return err
	}
	mask := 0
	for _, k := range kinds {
		mask |= kindBit(k)
	}
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT device_id, subscription FROM push_subs WHERE account_id = ? AND device_id != ?`, t.acct, deviceID)
	if err != nil {
		return err
	}
	var stale []string
	for rows.Next() {
		var otherID, otherSub string
		if err := rows.Scan(&otherID, &otherSub); err != nil {
			rows.Close()
			return err
		}
		var parsed webpush.Subscription
		if json.Unmarshal([]byte(otherSub), &parsed) == nil && parsed.Endpoint == s.Endpoint {
			stale = append(stale, otherID)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(stale) > 0 {
		isAuth, err := isAccountAuthorityTx(ctx, tx, t.acct, deviceID)
		if err != nil {
			return err
		}
		if !isAuth {
			return errPushTargetOwned
		}
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO push_subs (device_id, account_id, subscription, kinds)
		SELECT d.id, a.id, ?, ? FROM devices d JOIN accounts a ON a.id = d.account_id
		WHERE d.account_id = ? AND d.id = ? AND a.status = 0
		ON CONFLICT (device_id) DO UPDATE SET subscription = excluded.subscription, kinds = excluded.kinds
		WHERE push_subs.account_id = excluded.account_id`, sub, mask, t.acct, deviceID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNoRows
	}
	for _, otherID := range stale {
		if _, err := tx.ExecContext(ctx, `DELETE FROM push_subs WHERE account_id = ? AND device_id = ?`, t.acct, otherID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func kindMask(kinds []pb.NotifyKind) int {
	mask := 0
	for _, k := range kinds {
		mask |= kindBit(k)
	}
	return mask
}

func (p *pusher) setFCM(ctx context.Context, t *tstore, deviceID, token string, kinds []pb.NotifyKind) error {
	if !validNotifyKinds(kinds) {
		return pushInvalidError{msg: "unknown notification kind"}
	}
	if token == "" {
		_, err := t.db.ExecContext(ctx, `DELETE FROM fcm_targets WHERE account_id = ? AND device_id = ?`, t.acct, deviceID)
		return err
	}
	if len(token) > 4096 || strings.ContainsAny(token, " \n\t") {
		return pushInvalidError{msg: "malformed FCM token"}
	}
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var conflictCount int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM fcm_targets WHERE account_id = ? AND token = ? AND device_id != ?`, t.acct, token, deviceID).Scan(&conflictCount); err != nil {
		return err
	}
	if conflictCount > 0 {
		isAuth, err := isAccountAuthorityTx(ctx, tx, t.acct, deviceID)
		if err != nil {
			return err
		}
		if !isAuth {
			return errPushTargetOwned
		}
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO fcm_targets (device_id, account_id, token, kinds)
		SELECT d.id, a.id, ?, ? FROM devices d JOIN accounts a ON a.id = d.account_id
		WHERE d.account_id = ? AND d.id = ? AND a.status = 0
		ON CONFLICT (device_id) DO UPDATE SET token = excluded.token, kinds = excluded.kinds
		WHERE fcm_targets.account_id = excluded.account_id`, token, kindMask(kinds), t.acct, deviceID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNoRows
	}
	if conflictCount > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM fcm_targets WHERE account_id = ? AND token = ? AND device_id != ?`, t.acct, token, deviceID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

var pushText = map[pb.NotifyKind]string{
	pb.NotifyKind_NOTIFY_KIND_MACHINE_DISK: i18n.MachineStatusHomeWarning("zh-CN"),
	pb.NotifyKind_NOTIFY_KIND_SCHEDULED:    "定时任务有新结果",
	pb.NotifyKind_NOTIFY_KIND_ATTENTION:    "有会话在等你处理",
	pb.NotifyKind_NOTIFY_KIND_TURN_ENDED:   "一轮对话结束了",
	pb.NotifyKind_NOTIFY_KIND_SECURITY:     "有设备申请接管管理权",
}

// notify pushes a notification to subscribed clients. content is a
// serialized NOTIFY envelope for FCM and scheduled Web Push targets, or nil.
// With a dedupe key the notification is sent once per key; without one, once per session and
// kind within pushCoalesce.
func (p *pusher) notify(ctx context.Context, st *tstore, sessionID string, kind pb.NotifyKind, content []byte, dedupeKey string) error {
	return p.notifyTo(ctx, st, "", sessionID, kind, content, dedupeKey)
}

// notifyDevice sends to one device only, for account-level notices that must
// reach the current authority client rather than every member.
func (p *pusher) notifyDevice(ctx context.Context, st *tstore, deviceID, sessionID string, kind pb.NotifyKind, content []byte, dedupeKey string) error {
	return p.notifyTo(ctx, st, deviceID, sessionID, kind, content, dedupeKey)
}

func (p *pusher) deleteRecentLocked(key string) {
	if r, ok := p.recent[key]; ok {
		delete(p.recent, key)
		if p.recentByAccount[r.acct]--; p.recentByAccount[r.acct] <= 0 {
			delete(p.recentByAccount, r.acct)
		}
	}
	if node, ok := p.recentNodes[key]; ok {
		if node.dedupe {
			p.dedupeQueue.remove(node)
		} else {
			p.coalesceQueue.remove(node)
		}
		delete(p.recentNodes, key)
	}
}

func (p *pusher) sweepRecentQueueLocked(q *pushRecentList, ttl time.Duration, now time.Time) {
	for q.head != nil {
		k := q.head.key
		r, ok := p.recent[k]
		if !ok {
			node := q.head
			q.remove(node)
			delete(p.recentNodes, k)
			continue
		}
		if now.Sub(r.at) < ttl {
			break
		}
		p.deleteRecentLocked(k)
	}
}

func (p *pusher) sweepRecentLocked(now time.Time) {
	p.sweepRecentQueueLocked(&p.coalesceQueue, pushCoalesce, now)
	p.sweepRecentQueueLocked(&p.dedupeQueue, pushDedupe, now)
}

func (p *pusher) recordRecentLocked(key, acct string, at time.Time) {
	if _, ok := p.recent[key]; ok {
		p.deleteRecentLocked(key)
	}
	if p.recent == nil {
		p.recent = make(map[string]pushRecent)
	}
	if p.recentNodes == nil {
		p.recentNodes = make(map[string]*pushRecentNode)
	}
	if p.recentByAccount == nil {
		p.recentByAccount = make(map[string]int)
	}
	p.recent[key] = pushRecent{acct: acct, at: at}
	p.recentByAccount[acct]++
	dedupe := strings.HasPrefix(key, "d/")
	node := &pushRecentNode{key: key, dedupe: dedupe}
	if dedupe {
		p.dedupeQueue.pushBack(node)
	} else {
		p.coalesceQueue.pushBack(node)
	}
	p.recentNodes[key] = node
}

func (p *pusher) notifyTo(ctx context.Context, st *tstore, deviceID, sessionID string, kind pb.NotifyKind, content []byte, dedupeKey string, machineID ...string) error {
	_, ok := pushText[kind]
	if !ok {
		return invalid("unknown notification kind")
	}
	scope := sessionID
	if kind == pb.NotifyKind_NOTIFY_KIND_MACHINE_DISK && len(machineID) > 0 {
		scope = "machine:" + machineID[0]
	}
	key := pushRecentKey(st.acct, scope, kind, dedupeKey)
	window := pushCoalesce
	if dedupeKey != "" {
		window = pushDedupe
	}
	isSecurity := kind == pb.NotifyKind_NOTIFY_KIND_SECURITY
	maxAcctDelivery := maxAccountPushDeliveries
	if isSecurity {
		maxAcctDelivery = maxAccountSecurityPushDeliveries
	}
	checkRecent := func() (bool, error) {
		now := time.Now()
		if isSecurity {
			if p.security == nil {
				p.security = newPushBucket(maxSecurityPushRecent, maxAccountSecurityPushRecent, maxSecurityPushDeliveries, maxAccountSecurityPushDeliveries)
			}
			b := p.security
			b.sweepRecentLocked(now)
			if r, ok := b.recent[key]; ok && now.Sub(r.at) < window {
				return true, nil
			}
			if len(b.recent) >= b.maxRecent || b.recentByAccount[st.acct] >= b.maxAcctRecent {
				return false, errPushBusy
			}
			return false, nil
		}
		p.sweepRecentLocked(now)
		if r, ok := p.recent[key]; ok && now.Sub(r.at) < window {
			return true, nil
		}
		if len(p.recent) >= maxPushRecent || p.recentByAccount[st.acct] >= maxAccountPushRecent {
			return false, errPushBusy
		}
		return false, nil
	}
	p.mu.Lock()
	duplicate, err := checkRecent()
	p.mu.Unlock()
	if duplicate || err != nil {
		return err
	}

	type target struct{ device, sub, token string }
	var targets []target
	webQuery := `SELECT p.device_id, p.subscription FROM push_subs p JOIN devices d ON d.account_id = p.account_id AND d.id = p.device_id WHERE p.account_id = ? AND p.kinds & ? != 0`
	webArgs := []any{st.acct, kindBit(kind)}
	if deviceID != "" {
		webQuery += ` AND p.device_id = ?`
		webArgs = append(webArgs, deviceID)
	}
	webQuery += ` LIMIT ?`
	webArgs = append(webArgs, maxAcctDelivery+1)
	rows, err := st.reader.QueryContext(ctx, webQuery, webArgs...)
	if err != nil {
		return err
	}
	seenEndpoints := map[string]struct{}{}
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.device, &t.sub); err != nil {
			rows.Close()
			return err
		}
		var parsed webpush.Subscription
		if json.Unmarshal([]byte(t.sub), &parsed) == nil && parsed.Endpoint != "" {
			if _, dup := seenEndpoints[parsed.Endpoint]; dup {
				continue
			}
			seenEndpoints[parsed.Endpoint] = struct{}{}
		}
		targets = append(targets, t)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if p.fcm != nil {
		fcmQuery := `SELECT f.device_id, f.token FROM fcm_targets f JOIN devices d ON d.account_id = f.account_id AND d.id = f.device_id WHERE f.account_id = ? AND f.kinds & ? != 0`
		fcmArgs := []any{st.acct, kindBit(kind)}
		if deviceID != "" {
			fcmQuery += ` AND f.device_id = ?`
			fcmArgs = append(fcmArgs, deviceID)
		}
		fcmQuery += ` LIMIT ?`
		fcmArgs = append(fcmArgs, maxAcctDelivery+1)
		rows, err := st.reader.QueryContext(ctx, fcmQuery, fcmArgs...)
		if err != nil {
			return err
		}
		seenTokens := map[string]struct{}{}
		for rows.Next() {
			var t target
			if err := rows.Scan(&t.device, &t.token); err != nil {
				rows.Close()
				return err
			}
			if t.token != "" {
				if _, dup := seenTokens[t.token]; dup {
					continue
				}
				seenTokens[t.token] = struct{}{}
			}
			targets = append(targets, t)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if duplicate, err := checkRecent(); duplicate || err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	deliveries := p.deliveries
	busy := p.busy
	if isSecurity {
		deliveries = p.security.deliveries
		busy = p.security.busy
	}
	if len(targets) > cap(deliveries)-len(deliveries) || busy[st.acct]+len(targets) > maxAcctDelivery {
		return errPushBusy
	}
	if len(targets) > 0 {
		if !p.s.beginActivity() {
			return context.Canceled
		}
		// Hold a batch reservation while registering its delivery workers, so
		// Close cannot finish waiting between individual goroutine starts.
		defer p.s.activities.Done()
	}
	// Reserve every delivery before remembering the key. Rejected work can
	// be retried with the same key, and no notification is partially queued.
	for range targets {
		deliveries <- struct{}{}
	}
	if len(targets) > 0 {
		busy[st.acct] += len(targets)
	}
	if isSecurity {
		p.security.recordRecentLocked(key, st.acct, time.Now())
	} else {
		p.recordRecentLocked(key, st.acct, time.Now())
	}
	payload := webPushPayload(sessionID, kind, content, dedupeKey, machineID...)
	data := map[string]string{"session": sessionID, "kind": strconv.Itoa(int(kind))}
	if kind == pb.NotifyKind_NOTIFY_KIND_MACHINE_DISK && len(machineID) > 0 {
		data["machine"] = machineID[0]
		data["tag"] = pushNotificationTag(sessionID, kind, dedupeKey, machineID...)
	}
	if kind == pb.NotifyKind_NOTIFY_KIND_SCHEDULED {
		data["event"] = dedupeKey
	}
	if c := base64.StdEncoding.EncodeToString(content); len(content) > 0 && len(c) <= fcmMaxData {
		data["content"] = c
	}
	for _, t := range targets {
		p.s.activities.Add(1)
		go func() {
			defer p.s.activities.Done()
			defer func() {
				p.mu.Lock()
				if busy[st.acct]--; busy[st.acct] <= 0 {
					delete(busy, st.acct)
				}
				p.mu.Unlock()
				<-deliveries
			}()
			if t.sub != "" {
				p.send(st, t.device, t.sub, payload)
			} else {
				p.sendFCM(st, t.device, t.token, data)
			}
		}()
	}
	return nil
}

// RFC 8291: 4096 octets minus the 86-byte header, delimiter and GCM tag.
// Count the entire JSON, including base64 expansion and routing metadata.
const webPushMaxPayload = 3993

func webPushPayload(sessionID string, kind pb.NotifyKind, content []byte, dedupeKey string, machineID ...string) []byte {
	data := map[string]string{"title": "remote-agent", "body": pushText[kind], "tag": pushNotificationTag(sessionID, kind, dedupeKey, machineID...), "session": sessionID}
	if kind == pb.NotifyKind_NOTIFY_KIND_MACHINE_DISK && len(machineID) > 0 {
		data["machine"] = machineID[0]
	}
	generic, _ := json.Marshal(data)
	if (kind == pb.NotifyKind_NOTIFY_KIND_SCHEDULED || kind == pb.NotifyKind_NOTIFY_KIND_TURN_ENDED || kind == pb.NotifyKind_NOTIFY_KIND_MACHINE_DISK) && len(content) > 0 && base64.StdEncoding.EncodedLen(len(content)) <= webPushMaxPayload {
		data["content"] = base64.StdEncoding.EncodeToString(content)
		payload, _ := json.Marshal(data)
		if len(payload) <= webPushMaxPayload {
			return payload
		}
	}
	return generic
}

func (p *pusher) send(st *tstore, deviceID, sub string, payload []byte) {
	var s webpush.Subscription
	if json.Unmarshal([]byte(sub), &s) != nil || validatePushEndpoint(s.Endpoint) != nil {
		return
	}
	// webpush-go appends padding to the payload backing array. Each concurrent
	// delivery must own its input buffer.
	res, err := webpush.SendNotificationWithContext(p.s.ctx, bytes.Clone(payload), &s, &webpush.Options{
		HTTPClient: p.client, Subscriber: p.subscriber, VAPIDPublicKey: p.pub, VAPIDPrivateKey: p.priv,
		TTL: 3600, Urgency: webpush.UrgencyHigh, Topic: "",
	})
	if err != nil {
		slog.Warn("web push delivery failed", "device", deviceID)
		return
	}
	res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone:
		// The browser dropped the subscription: this one, not one the
		// device has registered since the delivery began.
		_, _ = st.db.ExecContext(p.s.ctx, `DELETE FROM push_subs WHERE account_id = ? AND device_id = ? AND subscription = ?`, st.acct, deviceID, sub)
	case res.StatusCode >= 300:
		slog.Warn("web push refused", "device", deviceID, "status", res.StatusCode)
	}
}

// registeredDevices counts the account's devices that push can reach. FCM
// registrations count only while this server can send to them.
func (p *pusher) registeredDevices(ctx context.Context, st *tstore) (uint32, error) {
	var n uint32
	err := st.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM (
		SELECT p.device_id FROM push_subs p JOIN devices d ON d.account_id = p.account_id AND d.id = p.device_id WHERE p.account_id = ?1
		UNION SELECT f.device_id FROM fcm_targets f JOIN devices d ON d.account_id = f.account_id AND d.id = f.device_id WHERE f.account_id = ?1 AND ?2)`, st.acct, p.fcm != nil).Scan(&n)
	return n, err
}

func (p *pusher) sendFCM(st *tstore, deviceID, token string, data map[string]string) {
	ctx, cancel := context.WithTimeout(p.s.ctx, 2*time.Minute)
	defer cancel()
	err := p.fcm.sendRetrying(ctx, token, data, 10*time.Minute)
	switch {
	case errors.Is(err, errFCMToken):
		_, _ = st.db.ExecContext(ctx, `DELETE FROM fcm_targets WHERE account_id = ? AND device_id = ? AND token = ?`, st.acct, deviceID, token)
	case err != nil:
		slog.Warn("fcm push", "device", deviceID, "err", err)
	}
}

// --- API ---

func (c *clientService) GetPushKey(ctx context.Context, req *connect.Request[pb.GetPushKeyRequest]) (*connect.Response[pb.GetPushKeyResponse], error) {
	return connect.NewResponse(&pb.GetPushKeyResponse{PublicKey: c.s.push.pub, MachineDiskNotifications: true}), nil
}

func (c *clientService) SetPushSubscription(ctx context.Context, req *connect.Request[pb.SetPushSubscriptionRequest]) (*connect.Response[pb.SetPushSubscriptionResponse], error) {
	d := deviceFrom(ctx)
	if d.kind != pb.DeviceKind_DEVICE_KIND_CLIENT {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("only clients subscribe"))
	}
	if len(req.Msg.SubscriptionJson) > 4096 {
		return nil, invalid("subscription too large")
	}
	if err := c.s.push.subscribe(ctx, c.s.tenantOf(d).store, d.id, req.Msg.SubscriptionJson, req.Msg.Kinds); err != nil {
		return nil, pushTargetError(err)
	}
	return connect.NewResponse(&pb.SetPushSubscriptionResponse{}), nil
}

func (c *clientService) SetPushTarget(ctx context.Context, req *connect.Request[pb.SetPushTargetRequest]) (*connect.Response[pb.SetPushTargetResponse], error) {
	d := deviceFrom(ctx)
	if d.kind != pb.DeviceKind_DEVICE_KIND_CLIENT {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("only clients subscribe"))
	}
	if len(req.Msg.Target) > 4096 {
		return nil, invalid("target too large")
	}
	var err error
	enabled := true
	st := c.s.tenantOf(d).store
	switch req.Msg.Type {
	case pb.PushType_PUSH_TYPE_WEB_PUSH:
		err = c.s.push.subscribe(ctx, st, d.id, req.Msg.Target, req.Msg.Kinds)
	case pb.PushType_PUSH_TYPE_FCM:
		err = c.s.push.setFCM(ctx, st, d.id, req.Msg.Target, req.Msg.Kinds)
		enabled = c.s.push.fcm != nil
	default:
		return nil, invalid("unknown push type")
	}
	if err != nil {
		return nil, pushTargetError(err)
	}
	return connect.NewResponse(&pb.SetPushTargetResponse{Enabled: enabled}), nil
}

func (m *machineService) Notify(ctx context.Context, req *connect.Request[pb.NotifyRequest]) (*connect.Response[pb.NotifyResponse], error) {
	id, err := machineFrom(ctx)
	if err != nil {
		return nil, err
	}
	if req.Msg.Kind == pb.NotifyKind_NOTIFY_KIND_SECURITY {
		return nil, invalid("security notifications are server-generated")
	}
	t := m.s.tenantFrom(ctx)
	if req.Msg.Kind == pb.NotifyKind_NOTIFY_KIND_MACHINE_DISK {
		if req.Msg.SessionId != "" || req.Msg.Content == nil {
			return nil, invalid("invalid machine notification scope")
		}
	} else {
		owner, err := t.store.sessionMachine(ctx, req.Msg.SessionId)
		if err != nil || owner != id {
			return nil, connect.NewError(connect.CodeNotFound, errors.New("unknown session"))
		}
	}
	var content []byte
	if req.Msg.Content != nil {
		if _, err := checkEnvelope(req.Msg.Content, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_NOTIFY, MachineId: id, SessionId: req.Msg.SessionId}); err != nil {
			return nil, err
		}
		content, _ = proto.Marshal(req.Msg.Content)
	}
	if len(req.Msg.DedupeKey) > 128 {
		return nil, invalid("dedupe key too long")
	}
	machineID := ""
	if req.Msg.Kind == pb.NotifyKind_NOTIFY_KIND_MACHINE_DISK {
		machineID = id
	}
	if err := m.s.push.notifyTo(ctx, t.store, "", req.Msg.SessionId, req.Msg.Kind, content, req.Msg.DedupeKey, machineID); err != nil {
		if errors.Is(err, errPushBusy) {
			return nil, connect.NewError(connect.CodeResourceExhausted, err)
		}
		var apiErr *connect.Error
		if errors.As(err, &apiErr) {
			return nil, err
		}
		return nil, internal(err)
	}
	devices, err := m.s.push.registeredDevices(ctx, t.store)
	if err != nil {
		// The notification itself is on its way.
		slog.Warn("count push devices", "err", err)
		return connect.NewResponse(&pb.NotifyResponse{}), nil
	}
	return connect.NewResponse(&pb.NotifyResponse{PushDevices: &devices}), nil
}
