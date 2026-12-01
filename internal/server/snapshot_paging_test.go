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
