package peerwire

import (
	"cmp"
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type snapshotVector struct {
	Name   string `json:"name"`
	Packet string `json:"packet_hex"`
	Accept bool   `json:"accept"`
}

func TestCapabilitySnapshotVectors(t *testing.T) {
	const now = uint64(1700000000000)
	a, b := fixture("machine", 2), fixture("client", 1)
	codec := fixtureCodec()
	file := "../../testdata/transport/wire/capability-snapshot.json"
	if os.Getenv("RA_WRITE_SNAPSHOT_VECTORS") == "1" {
		caps := &pb.MachineCapabilities{ImageUpload: true, MaxImagesPerMessage: 8, MaxUploadBytes: 32 << 20, UploadFormats: []pb.ImageFormat{1, 2, 3, 4}, ApprovalAlways: true, ScheduledTasks: true, FileUpload: true, MaxFileUploadBytes: 64 << 20, MaxFilesPerMessage: 8, SharedFiles: true, MaxSharedFileBytes: 512 << 20, MachineStatus: true, BlobChunkBytes: 768 << 10}
		var rows []snapshotVector
		for _, name := range []string{"full", "expired", "over_60_seconds", "wrong_head", "wrong_account", "old_instance", "missing_capabilities"} {
			c := NewContext(a.Public, b.Public, Hash([]byte("snapshot-connection"))[:16], 0, 1, 14, now, 2, false)
			message := &pb.CapabilitySnapshot{CapabilityId: Hash([]byte("snapshot"))[:16], Capabilities: caps, ExpiresAtMs: int64(now + 60000)}
			sender, scope := a, *codec
			switch name {
			case "expired":
				message.ExpiresAtMs = int64(now)
			case "over_60_seconds":
				message.ExpiresAtMs = int64(now + 60001)
			case "wrong_head":
				scope.head = Hash([]byte("wrong"))
			case "wrong_account":
				scope.account = []byte("1123456789abcdef0123456789abcdef")
			case "old_instance":
				sender.Instance = Hash([]byte("old-instance"))[:16]
				c.SenderInstance = sender.Instance
			case "missing_capabilities":
				message.Capabilities = nil
			}
			body, err := proto.Marshal(message)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := scope.seal(sender, b.Public, c, 14, body, append(append(Hash([]byte("frame"))[:16:16], Hash([]byte("context nonce"))[:12]...), Hash([]byte("body nonce"))[:12]...))
			if err != nil {
				t.Fatal(err)
			}
			rows = append(rows, snapshotVector{name, hex.EncodeToString(raw), name == "full"})
		}
		raw, _ := json.MarshalIndent(rows, "", "  ")
		if err := os.WriteFile(file, append(raw, '\n'), 0644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var rows []snapshotVector
	if err = json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			raw, err := hex.DecodeString(row.Packet)
			if err != nil {
				t.Fatal(err)
			}
			o, err := codec.open(raw, a.Public, b, now)
			if err == nil {
				_, err = CapabilityExpiry(o, now)
			}
			if (err == nil) != row.Accept {
				t.Fatalf("accepted=%v, want %v", err == nil, row.Accept)
			}
			if row.Accept {
				var snapshot pb.CapabilitySnapshot
				if err = proto.Unmarshal(o.Payload, &snapshot); err != nil || !snapshot.GetCapabilities().GetFileUpload() || snapshot.GetCapabilities().GetUploadFormats()[3] != pb.ImageFormat_IMAGE_FORMAT_GIF {
					t.Fatal("full capabilities were not preserved")
				}
			}
		})
	}
}

func TestCapabilitiesRepeatedTypesRemainReadable(t *testing.T) {
	const now = uint64(1700000000000)
	a, b := fixture("machine", 2), fixture("client", 1)
	body := PB(B(1, make([]byte, 16)), U(2, 1), U(2, 14), U(3, 1), U(3, 9), U(4, now+60000), U(5, 1), U(6, 1<<20))
	opened := Opened{Context: NewContext(a.Public, b.Public, make([]byte, 16), 0, 1, 1, now, 2, false), Type: 1, Payload: body}
	if until, err := CapabilityExpiry(opened, now); err != nil || until != now+60000 {
		t.Fatal("valid repeated capability list rejected", err)
	}
	f, err := ParseMessage(body, "Capabilities")
	if err != nil || f[5].U != 1 {
		t.Fatal("download flag unreadable", err)
	}
}

func TestDirectEventSubscriptionSchemaBounds(t *testing.T) {
	valid0, err := proto.Marshal(&pb.DirectEventSubscription{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := KnownPayload(2, 15, valid0); err != nil {
		t.Fatalf("empty subscription rejected: %v", err)
	}
	valid4, err := proto.Marshal(&pb.DirectEventSubscription{SessionIds: []string{"s1", "s2", "s3", "s4"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := KnownPayload(2, 15, valid4); err != nil {
		t.Fatalf("4-session subscription rejected: %v", err)
	}
	tooMany, err := proto.Marshal(&pb.DirectEventSubscription{SessionIds: []string{"s1", "s2", "s3", "s4", "s5"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := KnownPayload(2, 15, tooMany); err == nil {
		t.Fatal("5-session subscription should be rejected")
	}
	emptyID, err := proto.Marshal(&pb.DirectEventSubscription{SessionIds: []string{""}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := KnownPayload(2, 15, emptyID); err == nil {
		t.Fatal("empty session id should be rejected")
	}
}

func schemaNameForDescriptor(md protoreflect.MessageDescriptor) string {
	name := string(md.Name())
	if name == "PeerInputStatus" {
		return "InputStatus"
	}
	return name
}

func expectedSchemaKind(t *testing.T, fd protoreflect.FieldDescriptor) string {
	t.Helper()
	switch fd.Kind() {
	case protoreflect.BoolKind:
		return "bool"
	case protoreflect.Uint32Kind:
		return "u32"
	case protoreflect.Uint64Kind:
		return "u64"
	case protoreflect.Int32Kind:
		return "i32"
	case protoreflect.Int64Kind:
		return "i64"
	case protoreflect.BytesKind, protoreflect.StringKind:
		return "b"
	case protoreflect.EnumKind:
		vals := fd.Enum().Values()
		if vals.Len() == 0 {
			t.Fatalf("%s: empty enum %s", fd.FullName(), fd.Enum().FullName())
		}
		maxNum := int32(0)
		for i := 0; i < vals.Len(); i++ {
			num := int32(vals.Get(i).Number())
			if num > maxNum {
				maxNum = num
			}
		}
		return "e" + strconv.Itoa(int(maxNum))
	case protoreflect.MessageKind:
		return "m" + schemaNameForDescriptor(fd.Message())
	default:
		t.Fatalf("%s: unsupported protoreflect kind %v in peerwire schema", fd.FullName(), fd.Kind())
		return ""
	}
}

func TestSchemaDataDescriptorParity(t *testing.T) {
	visited := map[string]protoreflect.MessageDescriptor{}
	var walk func(md protoreflect.MessageDescriptor)
	walk = func(md protoreflect.MessageDescriptor) {
		name := schemaNameForDescriptor(md)
		if prev, ok := visited[name]; ok {
			if prev.FullName() != md.FullName() {
				t.Fatalf("duplicate schema name %q: %s vs %s", name, prev.FullName(), md.FullName())
			}
			return
		}
		visited[name] = md
		fields := md.Fields()
		for i := 0; i < fields.Len(); i++ {
			fd := fields.Get(i)
			if fd.Kind() == protoreflect.MessageKind {
				walk(fd.Message())
			}
		}
	}

	walk((&pb.MachineCapabilities{}).ProtoReflect().Descriptor())
	walk((&pb.PeerSignal{}).ProtoReflect().Descriptor())
	walk((&pb.TransportControl{}).ProtoReflect().Descriptor())
	transportMsgs := pb.File_remoteagent_v1_transport_proto.Messages()
	for i := 0; i < transportMsgs.Len(); i++ {
		walk(transportMsgs.Get(i))
	}

	for typ, name := range signalSchemas {
		if _, ok := visited[name]; !ok {
			t.Fatalf("signalSchemas[%d]=%q has no matching proto MessageDescriptor", typ, name)
		}
	}
	for typ, name := range controlSchemas {
		if _, ok := visited[name]; !ok {
			t.Fatalf("controlSchemas[%d]=%q has no matching proto MessageDescriptor", typ, name)
		}
	}

	for name, md := range visited {
		got, ok := schemaRules[name]
		if !ok {
			t.Fatalf("proto message %s (schema %q) is missing from schema_data.go", md.FullName(), name)
		}
		fields := md.Fields()
		want := make([]schemaRule, 0, fields.Len())
		for i := 0; i < fields.Len(); i++ {
			fd := fields.Get(i)
			want = append(want, schemaRule{
				N:        uint64(fd.Number()),
				Kind:     expectedSchemaKind(t, fd),
				Repeated: fd.IsList(),
			})
		}
		slices.SortFunc(want, func(a, b schemaRule) int {
			return cmp.Compare(a.N, b.N)
		})
		if !slices.Equal(got, want) {
			t.Fatalf("schema_data.go drift for %s (schema %q):\n got: %+v\nwant: %+v", md.FullName(), name, got, want)
		}
	}

	for name := range schemaRules {
		if _, ok := visited[name]; !ok {
			t.Fatalf("schema_data.go contains orphan message %q with no proto descriptor", name)
		}
	}
}

func TestCapabilitySnapshotAllFieldsRoundTrip(t *testing.T) {
	const now = uint64(1700000000000)
	a, b := fixture("machine", 2), fixture("client", 1)
	codec := fixtureCodec()

	caps := &pb.MachineCapabilities{}
	rm := caps.ProtoReflect()
	fields := rm.Descriptor().Fields()
	if fields.Len() == 0 {
		t.Fatal("MachineCapabilities has no fields")
	}
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		if fd.IsList() {
			list := rm.Mutable(fd).List()
			if fd.Kind() != protoreflect.EnumKind {
				t.Fatalf("unexpected repeated kind %v on %s", fd.Kind(), fd.FullName())
			}
			vals := fd.Enum().Values()
			for j := 0; j < vals.Len(); j++ {
				if num := vals.Get(j).Number(); num != 0 {
					list.Append(protoreflect.ValueOfEnum(num))
				}
			}
			if list.Len() == 0 {
				t.Fatalf("repeated enum %s populated zero values", fd.FullName())
			}
			continue
		}
		switch fd.Kind() {
		case protoreflect.BoolKind:
			rm.Set(fd, protoreflect.ValueOfBool(true))
		case protoreflect.Int32Kind:
			rm.Set(fd, protoreflect.ValueOfInt32(int32(fd.Number())*8))
		case protoreflect.Uint32Kind:
			rm.Set(fd, protoreflect.ValueOfUint32(uint32(fd.Number())*8))
		case protoreflect.Int64Kind:
			rm.Set(fd, protoreflect.ValueOfInt64(int64(fd.Number())<<20))
		default:
			t.Fatalf("unexpected scalar kind %v on %s", fd.Kind(), fd.FullName())
		}
		if !rm.Has(fd) {
			t.Fatalf("field %s was not populated to a non-zero value", fd.FullName())
		}
	}

	msg := &pb.CapabilitySnapshot{
		CapabilityId: Hash([]byte("all-fields-snapshot"))[:16],
		Capabilities: caps,
		ExpiresAtMs:  int64(now + 60000),
	}
	body, err := proto.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := NewContext(a.Public, b.Public, Hash([]byte("all-fields-conn"))[:16], 0, 1, 14, now, 2, false)
	entropy := append(append(Hash([]byte("f1"))[:16:16], Hash([]byte("n1"))[:12]...), Hash([]byte("n2"))[:12]...)
	sealed, err := codec.seal(a, b.Public, ctx, 14, body, entropy)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := codec.open(sealed, a.Public, b, now)
	if err != nil {
		t.Fatalf("codec.open rejected CapabilitySnapshot with all MachineCapabilities fields populated: %v", err)
	}
	until, err := CapabilityExpiry(opened, now)
	if err != nil || until != now+60000 {
		t.Fatalf("CapabilityExpiry(%+v) = (%d, %v), want (%d, nil)", opened.Type, until, err, now+60000)
	}
	var decoded pb.CapabilitySnapshot
	if err := proto.Unmarshal(opened.Payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(decoded.GetCapabilities(), caps) {
		t.Fatalf("round-tripped MachineCapabilities mismatch:\n got: %v\nwant: %v", decoded.GetCapabilities(), caps)
	}
}

func TestCapabilitySnapshotForwardCompatibleUnknownFields(t *testing.T) {
	const now = uint64(1700000000000)
	a, b := fixture("machine", 2), fixture("client", 1)
	codec := fixtureCodec()
	entropy := append(append(Hash([]byte("fc-f"))[:16:16], Hash([]byte("fc-n1"))[:12]...), Hash([]byte("fc-n2"))[:12]...)

	baseCaps := &pb.MachineCapabilities{
		ImageUpload:         true,
		MaxImagesPerMessage: 8,
		UploadFormats:       []pb.ImageFormat{pb.ImageFormat_IMAGE_FORMAT_JPEG, pb.ImageFormat_IMAGE_FORMAT_PNG},
		FileUpload:          true,
		MachineStatus:       true,
	}
	capsBytes, err := proto.Marshal(baseCaps)
	if err != nil {
		t.Fatal(err)
	}
	// Append forward-compatible future fields (> maxKnownTag 14):
	// tag 99 varint 1, and tag 100 length-delimited "v18x".
	capsWithFuture := append([]byte(nil), capsBytes...)
	capsWithFuture = append(capsWithFuture, PB(U(99, 1), B(100, []byte("v18x")))...)

	snapID := Hash([]byte("fc-snapshot"))[:16]
	snapBytes := PB(B(1, snapID), B(2, capsWithFuture), U(3, now+60000))

	ctx14 := NewContext(a.Public, b.Public, Hash([]byte("fc-conn"))[:16], 0, 1, 14, now, 2, false)
	sealed, err := codec.seal(a, b.Public, ctx14, 14, snapBytes, entropy)
	if err != nil {
		t.Fatalf("codec.seal CapabilitySnapshot with future MachineCapabilities fields: %v", err)
	}
	opened, err := codec.open(sealed, a.Public, b, now)
	if err != nil {
		t.Fatalf("codec.open rejected CapabilitySnapshot with future MachineCapabilities fields: %v", err)
	}
	until, err := CapabilityExpiry(opened, now)
	if err != nil || until != now+60000 {
		t.Fatalf("CapabilityExpiry = (%d, %v), want (%d, nil)", until, err, now+60000)
	}
	var gotSnap pb.CapabilitySnapshot
	if err := proto.Unmarshal(opened.Payload, &gotSnap); err != nil {
		t.Fatalf("proto.Unmarshal CapabilitySnapshot: %v", err)
	}
	gotCaps := gotSnap.GetCapabilities()
	if gotCaps == nil || !gotCaps.GetImageUpload() || gotCaps.GetMaxImagesPerMessage() != 8 || !gotCaps.GetFileUpload() || !gotCaps.GetMachineStatus() || len(gotCaps.GetUploadFormats()) != 2 {
		t.Fatalf("known MachineCapabilities fields were not preserved: %+v", gotCaps)
	}
	if len(gotCaps.ProtoReflect().GetUnknown()) == 0 {
		t.Fatal("expected unknown bytes to remain intact in opened CapabilitySnapshot payload")
	}

	// Negative 1: outer CapabilitySnapshot (Control 14 top-level) MUST remain strictly closed.
	outerUnknownSnap := append(append([]byte(nil), snapBytes...), PB(U(99, 1))...)
	if _, err := KnownPayload(2, 14, outerUnknownSnap); err != ErrPacket {
		t.Fatalf("outer CapabilitySnapshot unknown field err = %v, want ErrPacket", err)
	}

	// Negative 2: other TransportControl / PeerSignal schemas MUST remain strictly closed.
	ctrl1Unknown := PB(B(1, make([]byte, 16)), U(2, 1), U(3, 1), U(4, now+60000), U(99, 1))
	if _, err := KnownPayload(2, 1, ctrl1Unknown); err != ErrPacket {
		t.Fatalf("Control 1 Capabilities unknown field err = %v, want ErrPacket", err)
	}

	// Negative 3: reserved protobuf tag range 19000..19999 or out-of-order unknown tags inside MachineCapabilities MUST fail with ErrPacket.
	capsReserved := append(append([]byte(nil), capsBytes...), PB(U(19000, 1))...)
	if _, err := KnownPayload(2, 14, PB(B(1, snapID), B(2, capsReserved), U(3, now+60000))); err != ErrPacket {
		t.Fatalf("reserved tag 19000 in MachineCapabilities err = %v, want ErrPacket", err)
	}
	capsOutOfOrder := append(append([]byte(nil), capsBytes...), append(PB(U(100, 1)), PB(U(99, 1))...)...)
	if _, err := KnownPayload(2, 14, PB(B(1, snapID), B(2, capsOutOfOrder), U(3, now+60000))); err != ErrPacket {
		t.Fatalf("out-of-order unknown tags in MachineCapabilities err = %v, want ErrPacket", err)
	}
	// Truncated length-delimited unknown field inside MachineCapabilities MUST fail with ErrPacket.
	capsTruncated := append(append([]byte(nil), capsBytes...), 0xa2, 0x06, 0x05, 'x') // tag 100 bytes len=5 with only 1 byte
	if _, err := KnownPayload(2, 14, PB(B(1, snapID), B(2, capsTruncated), U(3, now+60000))); err != ErrPacket {
		t.Fatalf("truncated unknown field in MachineCapabilities err = %v, want ErrPacket", err)
	}
}
