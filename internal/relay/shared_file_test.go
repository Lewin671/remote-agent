package relay_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/remoteclient"
	"google.golang.org/protobuf/proto"
)

const testBlock = 768 << 10

func (f *fakeLocal) ReadBlobChunk(ctx context.Context, req *connect.Request[pb.ReadBlobChunkRequest]) (*connect.Response[pb.ReadBlobChunkResponse], error) {
	if o := agent.OriginFrom(ctx); o == nil || o.Kind != pb.OriginKind_ORIGIN_KIND_CLIENT || o.DeviceId == "" {
		return nil, connect.NewError(connect.CodePermissionDenied, nil)
	}
	data := make([]byte, testBlock)
	if req.Msg.GetSource().GetSharedFile().GetFileId() == "random" {
		_, _ = rand.Read(data)
	}
	return connect.NewResponse(&pb.ReadBlobChunkResponse{Data: data, TotalBytes: proto.Uint64(10)}), nil
}

func (f *fakeLocal) WriteBlobChunk(ctx context.Context, req *connect.Request[pb.WriteBlobChunkRequest]) (*connect.Response[pb.WriteBlobChunkResponse], error) {
	if o := agent.OriginFrom(ctx); o == nil || o.Kind != pb.OriginKind_ORIGIN_KIND_CLIENT || o.DeviceId == "" {
		return nil, connect.NewError(connect.CodePermissionDenied, nil)
	}
	if len(req.Msg.Data) != testBlock {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("bad chunk length"))
	}
	return connect.NewResponse(&pb.WriteBlobChunkResponse{Status: &pb.BlobWriteStatus{
		TransferId:     req.Msg.TransferId,
		Kind:           req.Msg.Kind,
		State:          pb.BlobWriteState_BLOB_WRITE_STATE_RECEIVING,
		PersistedBytes: testBlock,
		TotalBytes:     testBlock,
		BlobChunkBytes: testBlock,
	}}), nil
}

// Symmetric ReadBlobChunk and WriteBlobChunk envelopes are sealed without
// compression: a block of zeros and a random one produce identical ciphertext sizes.
func TestSharedFileBlocksAreSealedWithoutCompression(t *testing.T) {
	e := setup(t)
	e.backend.add(t, "sess1")
	e.startRelay()
	s := e.session(t, "sess1", 0)
	e.online(t, true)
	ctx := context.Background()
	var readSizes []int
	for _, id := range []string{"zeros", "random"} {
		cmd := &pb.Command{Kind: &pb.Command_ReadBlobChunk{ReadBlobChunk: &pb.ReadBlobChunkRequest{
			Source: &pb.BlobReadSource{Source: &pb.BlobReadSource_SharedFile{SharedFile: &pb.SharedFileSource{SessionId: "sess1", FileId: id}}},
		}}}
		env, err := e.client.Seal(s.MachineID, s.ID, remoteclient.NewRequestID(), time.Now().Add(time.Minute), cmd)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := e.client.API().Forward(ctx, forwardRequest(e.client, &pb.ForwardRequest{MachineId: s.MachineID, Command: env}))
		if err != nil {
			t.Fatal(err)
		}
		h := &pb.Header{}
		if err := proto.Unmarshal(raw.Msg.Result.Header, h); err != nil || h.Compression != pb.Compression_COMPRESSION_NONE {
			t.Fatalf("%s: compression %v %v", id, h.Compression, err)
		}
		readSizes = append(readSizes, len(raw.Msg.Result.Ciphertext))
		// Read-only: the same sealed request may be sent again and runs again.
		res, err := e.client.Forward(ctx, s.MachineID, env, remoteclient.MayHaveBeenDispatched)
		if err != nil || len(res.GetReadBlobChunk().GetData()) != testBlock {
			t.Fatalf("%s: %v %v", id, res, err)
		}
		if id == "zeros" && !bytes.Equal(res.GetReadBlobChunk().Data, make([]byte, testBlock)) {
			t.Fatal("wrong block")
		}
	}
	if readSizes[0] != readSizes[1] {
		t.Fatalf("read ciphertext lengths differ: %v", readSizes)
	}

	var writeSizes []int
	for i, kind := range []pb.BlobKind{pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, pb.BlobKind_BLOB_KIND_ATTACHMENT_FILE} {
		data := make([]byte, testBlock)
		if i == 1 {
			_, _ = rand.Read(data)
		}
		tid := "0123456789abcdef0123456789abcde" + string('0'+byte(i))
		cmd := &pb.Command{Kind: &pb.Command_WriteBlobChunk{WriteBlobChunk: &pb.WriteBlobChunkRequest{
			TransferId: tid,
			Kind:       kind,
			Offset:     0,
			Data:       data,
		}}}
		env, err := e.client.Seal(s.MachineID, "", remoteclient.NewRequestID(), time.Now().Add(time.Minute), cmd)
		if err != nil {
			t.Fatal(err)
		}
		h := &pb.Header{}
		if err := proto.Unmarshal(env.Header, h); err != nil || h.Compression != pb.Compression_COMPRESSION_NONE {
			t.Fatalf("write %d: compression %v %v", i, h.Compression, err)
		}
		writeSizes = append(writeSizes, len(env.Ciphertext))
		res, err := e.client.Forward(ctx, s.MachineID, env)
		if err != nil || res.GetWriteBlobChunk().GetStatus().GetKind() != kind {
			t.Fatalf("write %d: %v %v", i, res, err)
		}
	}
	if writeSizes[0] != writeSizes[1] {
		t.Fatalf("write ciphertext lengths differ: %v", writeSizes)
	}

	// The header binds ReadBlobChunk(shared_file) to its session.
	other := &pb.Command{Kind: &pb.Command_ReadBlobChunk{ReadBlobChunk: &pb.ReadBlobChunkRequest{
		Source: &pb.BlobReadSource{Source: &pb.BlobReadSource_SharedFile{SharedFile: &pb.SharedFileSource{SessionId: "sess2", FileId: "zeros"}}},
	}}}
	var ce *remoteclient.CommandError
	if _, err := e.client.Do(ctx, s, other); err == nil || !asCommandError(err, &ce) || ce.Code != "invalid_argument" {
		t.Fatalf("mismatched session: %v", err)
	}
}

func asCommandError(err error, target **remoteclient.CommandError) bool {
	ce, ok := err.(*remoteclient.CommandError)
	if ok {
		*target = ce
	}
	return ok
}

type failedChunkBackend struct {
	*fakeBackend
	code  connect.Code
	reads atomic.Int32
}
type failedChunkLocal struct {
	remoteagentv1connect.LocalServiceHandler
	owner *failedChunkBackend
}

func (b *failedChunkBackend) Local() remoteagentv1connect.LocalServiceHandler {
	return failedChunkLocal{b.fakeBackend.Local(), b}
}
func (l failedChunkLocal) ReadBlobChunk(context.Context, *connect.Request[pb.ReadBlobChunkRequest]) (*connect.Response[pb.ReadBlobChunkResponse], error) {
	l.owner.reads.Add(1)
	return nil, connect.NewError(l.owner.code, errors.New("read did not complete"))
}
func TestSharedFileReadFailuresAreAuthenticatedAndNotCached(t *testing.T) {
	for _, code := range []connect.Code{connect.CodeCanceled, connect.CodeDeadlineExceeded, connect.CodeAborted, connect.CodeNotFound, connect.CodePermissionDenied} {
		t.Run(code.String(), func(t *testing.T) {
			e := setup(t)
			e.backend.add(t, "sess1")
			b := &failedChunkBackend{fakeBackend: e.backend, code: code}
			e.startRelayBackend(b)
			s := e.session(t, "sess1", 0)
			e.online(t, true)
			env, err := e.client.Seal(s.MachineID, s.ID, remoteclient.NewRequestID(), time.Now().Add(time.Minute), &pb.Command{Kind: &pb.Command_ReadBlobChunk{ReadBlobChunk: &pb.ReadBlobChunkRequest{
				Source: &pb.BlobReadSource{Source: &pb.BlobReadSource_SharedFile{SharedFile: &pb.SharedFileSource{SessionId: s.ID, FileId: "file"}}},
			}}})
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				_, err = e.client.Forward(context.Background(), s.MachineID, env)
				var ce *remoteclient.CommandError
				if !errors.As(err, &ce) || !ce.FromDaemon || !ce.ReadOnly || ce.Code != code.String() || remoteclient.Uncertain(err) {
					t.Fatal(err)
				}
			}
			if b.reads.Load() != 2 {
				t.Fatalf("read failure was cached: %d", b.reads.Load())
			}
		})
	}
}
