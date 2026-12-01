package server

import (
	"bytes"
	"context"
	"net/http"
	"testing"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

func makeServerTestEnvelope(t *testing.T, kind pb.PayloadKind, machineID, sessionID string, seq uint64, payload []byte) *pb.Envelope {
	t.Helper()
	hdr, err := proto.Marshal(&pb.Header{
		Version:   uint32(devicesec.Version),
		Kind:      kind,
		MachineId: machineID,
		SessionId: sessionID,
		Seq:       seq,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &pb.Envelope{
		Header:     hdr,
		Ciphertext: payload,
	}
}

func TestSessionSnapshotStorageAndBeforeSeqPagination(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()

	mEd, mid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_MACHINE, "setup")
	if err != nil {
		t.Fatal(err)
	}
	cEd, cid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "")
	if err != nil {
		t.Fatal(err)
	}
	mToken := ts.login(t, mEd, mid)
	cToken := ts.login(t, cEd, cid)

	mClient := remoteagentv1connect.NewMachineServiceClient(http.DefaultClient, ts.url, withToken(mToken))
	cClient := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(cToken))

	sid := "sess-snap-1"
	keyEnv := makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_KEY, mid, sid, 1, bytes.Repeat([]byte{0x11}, 60))
	metaEnv := makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_META, mid, sid, 1, bytes.Repeat([]byte{0x22}, 60))
	if _, err := mClient.PutSession(ctx, connect.NewRequest(&pb.PutSessionRequest{
		SessionId: sid,
		Key:       keyEnv,
		Meta:      metaEnv,
	})); err != nil {
		t.Fatal(err)
	}

	// Upload 10 events with snapshot at seq=6.
	evs := make([]*pb.StoredEvent, 10)
	for i := 0; i < 10; i++ {
		seq := uint64(i + 1)
		evs[i] = &pb.StoredEvent{
			Seq:      seq,
			Envelope: makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_EVENT, mid, sid, seq, []byte{byte(seq)}),
		}
	}
	snap6 := makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT, mid, sid, 6, []byte("snap-v6"))
	if _, err := mClient.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
		SessionId:       sid,
		Events:          evs,
		SessionSnapshot: snap6,
	})); err != nil {
		t.Fatalf("UploadEvents with snap6: %v", err)
	}

	// Snapshot with seq > last_seq must fail with InvalidArgument.
	snapTooHigh := makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT, mid, sid, 11, []byte("snap-v11"))
	if _, err := mClient.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
		SessionId:       sid,
		SessionSnapshot: snapTooHigh,
	})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("expected InvalidArgument for snap seq > last_seq, got %v", err)
	}

	// Snapshot with wrong kind or wrong session_id must fail with InvalidArgument.
	snapWrongSession := makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT, mid, "other-sess", 6, []byte("bad"))
	if _, err := mClient.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
		SessionId:       sid,
		SessionSnapshot: snapWrongSession,
	})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("expected InvalidArgument for mismatched session_id, got %v", err)
	}

	// Stale snapshot (seq=4 < existing seq=6) must NOT overwrite seq=6.
	snap4 := makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT, mid, sid, 4, []byte("snap-v4-stale"))
	if _, err := mClient.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
		SessionId:       sid,
		SessionSnapshot: snap4,
	})); err != nil {
		t.Fatalf("UploadEvents with stale snap4: %v", err)
	}

	gotTail, err := cClient.GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{
		SessionId:       sid,
		AfterSeq:        6,
		Limit:           10,
		IncludeSnapshot: true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotTail.Msg.GetSessionSnapshot().GetCiphertext(), []byte("snap-v6")) {
		t.Fatalf("expected stored snapshot snap-v6, got %q", gotTail.Msg.GetSessionSnapshot().GetCiphertext())
	}
	if !gotTail.Msg.HasEarlier || gotTail.Msg.More || len(gotTail.Msg.Events) != 4 || gotTail.Msg.Events[0].Seq != 7 {
		t.Fatalf("unexpected tail GetEvents: hasEarlier=%v more=%v len=%d", gotTail.Msg.HasEarlier, gotTail.Msg.More, len(gotTail.Msg.Events))
	}

	// Newer snapshot (seq=10 >= 6) replaces existing slot.
	snap10 := makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT, mid, sid, 10, []byte("snap-v10"))
	if _, err := mClient.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
		SessionId:       sid,
		SessionSnapshot: snap10,
	})); err != nil {
		t.Fatalf("UploadEvents with snap10: %v", err)
	}
	gotSnap10, err := cClient.GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{
		SessionId:       sid,
		AfterSeq:        10,
		IncludeSnapshot: true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotSnap10.Msg.GetSessionSnapshot().GetCiphertext(), []byte("snap-v10")) || !gotSnap10.Msg.HasEarlier {
		t.Fatalf("expected snap-v10 and hasEarlier=true, got %q hasEarlier=%v", gotSnap10.Msg.GetSessionSnapshot().GetCiphertext(), gotSnap10.Msg.HasEarlier)
	}

	// Upward pagination via before_seq: request limit=4 before seq=7 -> returns [3,4,5,6] with has_earlier=true, more=true.
	p1, err := cClient.GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{
		SessionId: sid,
		BeforeSeq: 7,
		Limit:     4,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(p1.Msg.Events) != 4 || p1.Msg.Events[0].Seq != 3 || p1.Msg.Events[3].Seq != 6 || !p1.Msg.HasEarlier || !p1.Msg.More {
		t.Fatalf("unexpected before_seq=7 page: len=%d first=%d last=%d hasEarlier=%v more=%v",
			len(p1.Msg.Events), p1.Msg.Events[0].Seq, p1.Msg.Events[len(p1.Msg.Events)-1].Seq, p1.Msg.HasEarlier, p1.Msg.More)
	}

	// Next upward page before seq=3 -> returns [1,2] with has_earlier=false, more=true.
	p2, err := cClient.GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{
		SessionId: sid,
		BeforeSeq: 3,
		Limit:     4,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(p2.Msg.Events) != 2 || p2.Msg.Events[0].Seq != 1 || p2.Msg.Events[1].Seq != 2 || p2.Msg.HasEarlier || !p2.Msg.More {
		t.Fatalf("unexpected before_seq=3 page: len=%d hasEarlier=%v more=%v", len(p2.Msg.Events), p2.Msg.HasEarlier, p2.Msg.More)
	}

	// Byte-capped upward pagination: large events (~400 KiB each) must return a contiguous slice ending right at before_seq-1 <= maxEventPageBytes.
	bigSid := "sess-big-before"
	if _, err := mClient.PutSession(ctx, connect.NewRequest(&pb.PutSessionRequest{
		SessionId: bigSid,
		Key:       makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_KEY, mid, bigSid, 1, bytes.Repeat([]byte{0x11}, 60)),
		Meta:      makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_META, mid, bigSid, 1, bytes.Repeat([]byte{0x22}, 60)),
	})); err != nil {
		t.Fatal(err)
	}
	chunk := bytes.Repeat([]byte{0x5a}, 400*1024)
	for seq := uint64(1); seq <= 5; seq++ {
		if _, err := mClient.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
			SessionId: bigSid,
			Events: []*pb.StoredEvent{{
				Seq:      seq,
				Envelope: makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_EVENT, mid, bigSid, seq, chunk),
			}},
		})); err != nil {
			t.Fatal(err)
		}
	}
	bigPage, err := cClient.GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{
		SessionId: bigSid,
		BeforeSeq: 6,
		Limit:     200,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if proto.Size(bigPage.Msg) > maxEventPageBytes {
		t.Fatalf("before_seq page size %d exceeds maxEventPageBytes %d", proto.Size(bigPage.Msg), maxEventPageBytes)
	}
	if len(bigPage.Msg.Events) != 2 || bigPage.Msg.Events[0].Seq != 4 || bigPage.Msg.Events[1].Seq != 5 || !bigPage.Msg.HasEarlier {
		t.Fatalf("expected contiguous byte-capped slice [4,5] with hasEarlier=true, got len=%d hasEarlier=%v", len(bigPage.Msg.Events), bigPage.Msg.HasEarlier)
	}
}

func TestSessionSnapshotQuotaDiskLowAndArchiveAccounting(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()

	m1Ed, m1ID, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_MACHINE, "setup")
	if err != nil {
		t.Fatal(err)
	}
	m2Ed, m2ID, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_MACHINE, "")
	if err != nil {
		t.Fatal(err)
	}
	phone := ts.authority(t)
	m1Client := remoteagentv1connect.NewMachineServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, m1Ed, m1ID)))
	m2Client := remoteagentv1connect.NewMachineServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, m2Ed, m2ID)))
	admin := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, phone.phoneEd, phone.phoneID)))

	putSess := func(mc remoteagentv1connect.MachineServiceClient, mid, sid string) {
		t.Helper()
		if _, err := mc.PutSession(ctx, connect.NewRequest(&pb.PutSessionRequest{
			SessionId: sid,
			Key:       makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_KEY, mid, sid, 1, bytes.Repeat([]byte{0x11}, 60)),
			Meta:      makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_META, mid, sid, 1, bytes.Repeat([]byte{0x22}, 60)),
		})); err != nil {
			t.Fatal(err)
		}
	}
	putSess(m1Client, m1ID, "s-m1")
	putSess(m2Client, m2ID, "s-m2")

	assertExactEventBytes := func(step string) int64 {
		t.Helper()
		var stored, sumEvs, sumSnaps int64
		if err := ts.srv.store.db.QueryRowContext(ctx, `SELECT
			event_bytes,
			(SELECT COALESCE(SUM(LENGTH(envelope)), 0) FROM events WHERE account_id = accounts.id),
			(SELECT COALESCE(SUM(LENGTH(envelope)), 0) FROM session_snapshots WHERE account_id = accounts.id)
			FROM accounts WHERE id = ?`, ts.acct()).Scan(&stored, &sumEvs, &sumSnaps); err != nil {
			t.Fatalf("%s: query accounting: %v", step, err)
		}
		if stored != sumEvs+sumSnaps {
			t.Fatalf("%s: accounts.event_bytes = %d, want events(%d) + snapshots(%d) = %d", step, stored, sumEvs, sumSnaps, sumEvs+sumSnaps)
		}
		return stored
	}

	// 1. Event + snapshot upload on m1 and m2 tracks exact event + snapshot bytes.
	ev1 := &pb.StoredEvent{Seq: 1, Envelope: makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_EVENT, m1ID, "s-m1", 1, bytes.Repeat([]byte("e"), 100))}
	ev2 := &pb.StoredEvent{Seq: 2, Envelope: makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_EVENT, m1ID, "s-m1", 2, bytes.Repeat([]byte("e"), 100))}
	snap1 := makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT, m1ID, "s-m1", 1, bytes.Repeat([]byte("s"), 200))
	if _, err := m1Client.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
		SessionId:       "s-m1",
		Events:          []*pb.StoredEvent{ev1, ev2},
		SessionSnapshot: snap1,
	})); err != nil {
		t.Fatalf("m1 initial upload: %v", err)
	}
	afterM1 := assertExactEventBytes("after m1 initial")

	m2Ev1 := &pb.StoredEvent{Seq: 1, Envelope: makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_EVENT, m2ID, "s-m2", 1, bytes.Repeat([]byte("f"), 120))}
	m2Snap1 := makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT, m2ID, "s-m2", 1, bytes.Repeat([]byte("t"), 300))
	if _, err := m2Client.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
		SessionId:       "s-m2",
		Events:          []*pb.StoredEvent{m2Ev1},
		SessionSnapshot: m2Snap1,
	})); err != nil {
		t.Fatalf("m2 initial upload: %v", err)
	}
	afterM2 := assertExactEventBytes("after m2 initial")
	if afterM2 <= afterM1 {
		t.Fatalf("expected m2 upload to grow event_bytes: %d -> %d", afterM1, afterM2)
	}

	// 2. Overwriting snapshot with larger then smaller payload adjusts event_bytes by exact delta.
	snap2Big := makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT, m1ID, "s-m1", 2, bytes.Repeat([]byte("L"), 600))
	if _, err := m1Client.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
		SessionId:       "s-m1",
		SessionSnapshot: snap2Big,
	})); err != nil {
		t.Fatalf("m1 overwrite larger snapshot: %v", err)
	}
	afterBig := assertExactEventBytes("after larger snapshot overwrite")
	if afterBig <= afterM2 {
		t.Fatalf("expected larger snapshot to increase event_bytes: %d -> %d", afterM2, afterBig)
	}

	snap2Small := makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT, m1ID, "s-m1", 2, bytes.Repeat([]byte("s"), 80))
	if _, err := m1Client.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
		SessionId:       "s-m1",
		SessionSnapshot: snap2Small,
	})); err != nil {
		t.Fatalf("m1 overwrite smaller snapshot: %v", err)
	}
	afterSmall := assertExactEventBytes("after smaller snapshot overwrite")
	if afterSmall >= afterBig {
		t.Fatalf("expected smaller snapshot to decrease event_bytes: %d -> %d", afterBig, afterSmall)
	}

	// Stale snapshot (seq=1 < stored seq=2) must not alter stored snapshot or event_bytes.
	snapStale := makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT, m1ID, "s-m1", 1, bytes.Repeat([]byte("X"), 900))
	if _, err := m1Client.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
		SessionId:       "s-m1",
		SessionSnapshot: snapStale,
	})); err != nil {
		t.Fatalf("m1 stale snapshot: %v", err)
	}
	if got := assertExactEventBytes("after stale snapshot"); got != afterSmall {
		t.Fatalf("stale snapshot changed event_bytes: %d != %d", got, afterSmall)
	}

	// 3. Reject snapshot-only upload when diskLow is true (even if shrinking!).
	ts.srv.diskLow.Store(true)
	snapDiskLow := makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT, m1ID, "s-m1", 2, []byte("tiny"))
	if _, err := m1Client.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
		SessionId:       "s-m1",
		SessionSnapshot: snapDiskLow,
	})); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("expected ResourceExhausted on diskLow snapshot-only upload, got %v", err)
	}
	ts.srv.diskLow.Store(false)
	assertExactEventBytes("after diskLow rejection")

	// 4. Enforce account eventBytes quota on snapshot-only AND event+snapshot uploads.
	origTrial := plans["trial"]
	plans["trial"] = plan{
		name:       "trial",
		devices:    origTrial.devices,
		machines:   origTrial.machines,
		sessions:   origTrial.sessions,
		eventBytes: afterSmall + 200,
		imageBytes: origTrial.imageBytes,
		imageRows:  origTrial.imageRows,
		revoked:    origTrial.revoked,
		prefs:      origTrial.prefs,
		streams:    origTrial.streams,
	}
	t.Cleanup(func() { plans["trial"] = origTrial })
	if _, err := ts.srv.store.db.ExecContext(ctx, `UPDATE accounts SET plan = 'trial' WHERE id = ?`, ts.acct()); err != nil {
		t.Fatal(err)
	}
	m1QuotaClient := remoteagentv1connect.NewMachineServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, m1Ed, m1ID)))

	// Snapshot-only exceeding quota must fail and leave existing snapshot intact.
	snapOverQuota := makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT, m1ID, "s-m1", 2, bytes.Repeat([]byte("Q"), 500))
	if _, err := m1QuotaClient.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
		SessionId:       "s-m1",
		SessionSnapshot: snapOverQuota,
	})); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("expected ResourceExhausted for snapshot-only quota overflow, got %v", err)
	}
	// Event (small enough alone) + snapshot (combined > quota) must fail atomically without persisting the event.
	ev3 := &pb.StoredEvent{Seq: 3, Envelope: makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_EVENT, m1ID, "s-m1", 3, bytes.Repeat([]byte("e"), 50))}
	snap3Over := makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT, m1ID, "s-m1", 3, bytes.Repeat([]byte("Q"), 400))
	if _, err := m1QuotaClient.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
		SessionId:       "s-m1",
		Events:          []*pb.StoredEvent{ev3},
		SessionSnapshot: snap3Over,
	})); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("expected ResourceExhausted for event+snapshot quota overflow, got %v", err)
	}
	assertExactEventBytes("after quota rejections")

	// 5. Deleting m1's archive must retain m2's event + snapshot bytes in accounts.event_bytes,
	// and deleting m2's archive afterwards must bring accounts.event_bytes to exact 0.
	remIDs := []string{m1ID, m2ID}
	if remIDs[0] > remIDs[1] {
		remIDs[0], remIDs[1] = remIDs[1], remIDs[0]
	}
	if err := ts.removeViaState(t, remIDs...); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.DeleteMachineRecords(ctx, connect.NewRequest(&pb.DeleteMachineRecordsRequest{MachineId: m1ID})); err != nil {
		t.Fatalf("DeleteMachineRecords m1: %v", err)
	}
	remAfterM1Delete := assertExactEventBytes("after m1 archive deletion")
	if remAfterM1Delete == 0 {
		t.Fatal("expected m2 event + snapshot bytes to remain after m1 deletion")
	}
	if _, err := admin.DeleteMachineRecords(ctx, connect.NewRequest(&pb.DeleteMachineRecordsRequest{MachineId: m2ID})); err != nil {
		t.Fatalf("DeleteMachineRecords m2: %v", err)
	}
	if finalBytes := assertExactEventBytes("after m2 archive deletion"); finalBytes != 0 {
		t.Fatalf("expected 0 event_bytes after deleting all machines, got %d", finalBytes)
	}
}

func TestGetEventsAndSnapshotSingleReadTransaction(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()

	mEd, mid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_MACHINE, "setup")
	if err != nil {
		t.Fatal(err)
	}
	cEd, cid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "")
	if err != nil {
		t.Fatal(err)
	}
	mClient := remoteagentv1connect.NewMachineServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, mEd, mid)))
	cClient := remoteagentv1connect.NewClientServiceClient(http.DefaultClient, ts.url, withToken(ts.login(t, cEd, cid)))

	const sid = "sess-tx-read"
	if _, err := mClient.PutSession(ctx, connect.NewRequest(&pb.PutSessionRequest{
		SessionId: sid,
		Key:       makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_KEY, mid, sid, 1, bytes.Repeat([]byte{0x11}, 60)),
		Meta:      makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_META, mid, sid, 1, bytes.Repeat([]byte{0x22}, 60)),
	})); err != nil {
		t.Fatal(err)
	}

	initialEvs := make([]*pb.StoredEvent, 10)
	for i := range 10 {
		seq := uint64(i + 1)
		initialEvs[i] = &pb.StoredEvent{
			Seq:      seq,
			Envelope: makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_EVENT, mid, sid, seq, []byte{byte(seq)}),
		}
	}
	snap6 := makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT, mid, sid, 6, []byte("snap-6"))
	if _, err := mClient.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
		SessionId:       sid,
		Events:          initialEvs,
		SessionSnapshot: snap6,
	})); err != nil {
		t.Fatal(err)
	}

	// Deterministically commit events [11..15] + snap-15 right between reading events and reading session_snapshots.
	var hooked bool
	ts.srv.store.testAfterEventsRead = func() {
		if hooked {
			return
		}
		hooked = true
		newer := make([]*pb.StoredEvent, 5)
		for i := range 5 {
			seq := uint64(11 + i)
			newer[i] = &pb.StoredEvent{
				Seq:      seq,
				Envelope: makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_EVENT, mid, sid, seq, []byte{byte(seq)}),
			}
		}
		snap15 := makeServerTestEnvelope(t, pb.PayloadKind_PAYLOAD_KIND_SESSION_SNAPSHOT, mid, sid, 15, []byte("snap-15"))
		if _, err := mClient.UploadEvents(ctx, connect.NewRequest(&pb.UploadEventsRequest{
			SessionId:       sid,
			Events:          newer,
			SessionSnapshot: snap15,
		})); err != nil {
			t.Errorf("concurrent UploadEvents failed: %v", err)
		}
	}
	t.Cleanup(func() { ts.srv.store.testAfterEventsRead = nil })

	res, err := cClient.GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{
		SessionId:       sid,
		AfterSeq:        6,
		Limit:           100,
		IncludeSnapshot: true,
	}))
	if err != nil {
		t.Fatalf("GetEvents: %v", err)
	}
	if !hooked {
		t.Fatal("expected testAfterEventsRead hook to fire")
	}
	if len(res.Msg.Events) != 4 || res.Msg.Events[len(res.Msg.Events)-1].Seq != 10 || res.Msg.More {
		t.Fatalf("expected events [7..10] with more=false, got len=%d more=%v", len(res.Msg.Events), res.Msg.More)
	}
	var gotHdr pb.Header
	if err := proto.Unmarshal(res.Msg.GetSessionSnapshot().GetHeader(), &gotHdr); err != nil {
		t.Fatalf("unmarshal snapshot header: %v", err)
	}
	if gotHdr.Seq != 6 || !bytes.Equal(res.Msg.GetSessionSnapshot().GetCiphertext(), []byte("snap-6")) {
		t.Fatalf("GetEvents leaked post-commit snapshot seq=%d (%q) ahead of event tail seq=10", gotHdr.Seq, res.Msg.GetSessionSnapshot().GetCiphertext())
	}

	// Next GetEvents observes the committed [11..15] and snap-15.
	res2, err := cClient.GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{
		SessionId:       sid,
		AfterSeq:        10,
		Limit:           100,
		IncludeSnapshot: true,
	}))
	if err != nil {
		t.Fatalf("second GetEvents: %v", err)
	}
	if len(res2.Msg.Events) != 5 || !bytes.Equal(res2.Msg.GetSessionSnapshot().GetCiphertext(), []byte("snap-15")) {
		t.Fatalf("expected 5 new events and snap-15 on subsequent read, got len=%d snap=%q", len(res2.Msg.Events), res2.Msg.GetSessionSnapshot().GetCiphertext())
	}
}
