package deviceauth

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

func TestAuthenticateAndAcceptRawCommandCompressionRule(t *testing.T) {
	c := newCurrentChain(t)
	machine := c.machineEndpoint(t, "")
	defer machine.Close()
	client := c.clientEndpoint(t)
	defer client.Close()

	now := uint64(time.Now().UnixMilli())

	// Mirror relay/security.go's Validate callback which calls Unpack(h, plain).
	validateLikeRelay := func(h devicesec.Header, plain []byte) error {
		unpacked, err := Unpack(h, plain)
		if err != nil {
			return RejectedEntry("invalid_body", devicesec.ErrInvalid)
		}
		var cmd pb.Command
		if proto.Unmarshal(unpacked, &cmd) != nil {
			return RejectedEntry("invalid_body", devicesec.ErrInvalid)
		}
		return nil
	}

	// 1. Compressed normal command must succeed through Authenticate -> AcceptAuthenticated + Validate.
	normalPlain, err := proto.Marshal(&pb.Command{
		ProtocolVersion: 18,
		Kind: &pb.Command_Send{
			Send: &pb.SendRequest{
				SessionId: "session-normal",
				Text:      string(bytes.Repeat([]byte("compressible-payload-"), 64)),
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	normalWire, err := client.Prepare(devicesec.Header{
		Purpose:  devicesec.Command,
		Kind:     5,
		Machine:  c.machine.ID,
		Session:  "session-normal",
		Request:  "req-compressed-normal-1",
		Deadline: now + 60_000,
	}, nil, normalPlain)
	if err != nil {
		t.Fatal(err)
	}
	normalHdr, err := devicesec.ParseHeader(normalWire.Header)
	if err != nil || normalHdr.Compression != 1 {
		t.Fatalf("expected compressed normal command wire header, got compression=%d err=%v", normalHdr.Compression, err)
	}
	normalAuth, err := machine.Authenticate(normalWire, nil, now)
	if err != nil {
		t.Fatalf("Authenticate normal compressed command: %v", err)
	}
	called := 0
	out, err := machine.AcceptAuthenticated(context.Background(), normalAuth, now, AcceptOptions{
		Evidence: true,
		Validate: validateLikeRelay,
	}, func(h devicesec.Header, plain []byte) (Completion, error) {
		called++
		return Final([]byte("ok")), nil
	})
	if err != nil || string(out) != "ok" || called != 1 {
		t.Fatalf("compressed normal command failed: out=%q err=%v called=%d", out, err, called)
	}

	// 2. Compressed WriteBlobChunk must be rejected with invalid_body / ErrInvalid.
	rawPlain, err := proto.Marshal(&pb.Command{
		ProtocolVersion: 18,
		Kind: &pb.Command_WriteBlobChunk{
			WriteBlobChunk: &pb.WriteBlobChunkRequest{
				TransferId: "upload-1",
				Kind:       pb.BlobKind_BLOB_KIND_ATTACHMENT_FILE,
				Offset:     0,
				Data:       bytes.Repeat([]byte{0x00}, 4096),
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	compressedRawWire, err := client.Prepare(devicesec.Header{
		Purpose:  devicesec.Command,
		Kind:     5,
		Machine:  c.machine.ID,
		Request:  "req-compressed-raw-chunk-1",
		Deadline: now + 60_000,
	}, nil, rawPlain)
	if err != nil {
		t.Fatal(err)
	}
	rawHdr, err := devicesec.ParseHeader(compressedRawWire.Header)
	if err != nil || rawHdr.Compression != 1 {
		t.Fatalf("expected compressed WriteBlobChunk wire header, got compression=%d err=%v", rawHdr.Compression, err)
	}
	rawAuth, err := machine.Authenticate(compressedRawWire, nil, now)
	if err != nil {
		t.Fatalf("Authenticate compressed WriteBlobChunk: %v", err)
	}
	rawCalled := 0
	_, err = machine.AcceptAuthenticated(context.Background(), rawAuth, now, AcceptOptions{
		Evidence: true,
		Validate: validateLikeRelay,
	}, func(h devicesec.Header, plain []byte) (Completion, error) {
		rawCalled++
		return Final([]byte("should-not-run")), nil
	})
	if rawCalled != 0 {
		t.Fatalf("compressed WriteBlobChunk executed handler")
	}
	var decision *EntryDecision
	if !errors.As(err, &decision) || decision.Outcome != "rejected" || decision.Reason != "invalid_body" || !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("compressed WriteBlobChunk err = %#v, want rejected invalid_body wrapping ErrInvalid", err)
	}

	// 3. Uncompressed WriteBlobChunk must succeed.
	uncompressedRawWire, err := client.PrepareUncompressed(devicesec.Header{
		Purpose:  devicesec.Command,
		Kind:     5,
		Machine:  c.machine.ID,
		Request:  "req-uncompressed-raw-chunk-1",
		Deadline: now + 60_000,
	}, nil, rawPlain)
	if err != nil {
		t.Fatal(err)
	}
	uncompressedAuth, err := machine.Authenticate(uncompressedRawWire, nil, now)
	if err != nil {
		t.Fatalf("Authenticate uncompressed WriteBlobChunk: %v", err)
	}
	out, err = machine.AcceptAuthenticated(context.Background(), uncompressedAuth, now, AcceptOptions{
		Evidence: true,
		Validate: validateLikeRelay,
	}, func(h devicesec.Header, plain []byte) (Completion, error) {
		rawCalled++
		return Final([]byte("chunk-ok")), nil
	})
	if err != nil || string(out) != "chunk-ok" || rawCalled != 1 {
		t.Fatalf("uncompressed WriteBlobChunk failed: out=%q err=%v called=%d", out, err, rawCalled)
	}
}

func TestInstallRejectsDifferentSecretAtSameContentEpoch(t *testing.T) {
	c := newCurrentChain(t)
	machine := c.machineEndpoint(t, "")
	defer machine.Close()

	var nextRecovery [32]byte
	nextRecovery[0] = 0xAB
	wrongSecret := bytes.Repeat([]byte{0xEE}, 32)
	rot, err := testBuildRecoveryKeyRotation(c.withClient, wrongSecret, nextRecovery, c.phoneEd, c.withClient.Core.IssuedAt+1000)
	if err != nil {
		t.Fatal(err)
	}
	if rot.Core.ContentEpoch != c.withClient.Core.ContentEpoch {
		t.Fatalf("expected same ContentEpoch, got %d vs %d", rot.Core.ContentEpoch, c.withClient.Core.ContentEpoch)
	}
	if err := machine.Install([]devicesec.State{rot}, []*devicesec.RecoveryStatement{nil}); !errors.Is(err, devicesec.ErrUntrusted) {
		t.Fatalf("Install with changed secret at same ContentEpoch = %v, want ErrUntrusted", err)
	}
}

func TestEndpointSaveAtomicAndPermissions(t *testing.T) {
	c := newCurrentChain(t)
	ep := c.machineEndpoint(t, "")
	defer ep.Close()

	dir := t.TempDir()
	path := filepath.Join(dir, "security.db")
	if err := ep.Touch(42_000); err != nil {
		t.Fatal(err)
	}
	if err := ep.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("saved DB perm = %o, want 0600", info.Mode().Perm())
	}
	// Replace an existing database with a higher floor and verify standalone consistency.
	if err := ep.Touch(99_000); err != nil {
		t.Fatal(err)
	}
	if err := ep.Save(path); err != nil {
		t.Fatalf("second Save: %v", err)
	}
	if err := ep.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenEndpoint(path)
	if err != nil {
		t.Fatalf("OpenEndpoint: %v", err)
	}
	defer reopened.Close()
	if reopened.Floor() < 99_000 {
		t.Fatalf("reopened floor = %d, want >= 99000", reopened.Floor())
	}
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("reopened DB perm = %o, want 0600", info.Mode().Perm())
	}
}
