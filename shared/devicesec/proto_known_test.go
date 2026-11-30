package devicesec_test

import (
	"errors"
	"testing"

	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func appendUnknownVarint(b []byte, fieldNum protowire.Number, val uint64) []byte {
	out := append([]byte(nil), b...)
	out = protowire.AppendTag(out, fieldNum, protowire.VarintType)
	out = protowire.AppendVarint(out, val)
	return out
}

func TestHasUnknownFieldsAndUnmarshalKnown(t *testing.T) {
	if devicesec.HasUnknownFields(nil) {
		t.Fatal("nil interface should not have unknown fields")
	}
	var typedNil *v1.Event
	if devicesec.HasUnknownFields(typedNil) {
		t.Fatal("typed nil should not have unknown fields")
	}
	if err := devicesec.UnmarshalKnown(nil, typedNil); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("typed nil UnmarshalKnown err = %v, want ErrInvalid", err)
	}

	// Clean message with singular Timestamp.
	cleanEv := &v1.Event{
		Seq:       1,
		SessionId: "s-1",
		Time:      &timestamppb.Timestamp{Seconds: 100, Nanos: 5},
		Kind:      &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "hello"}},
	}
	rawEv, err := proto.Marshal(cleanEv)
	if err != nil {
		t.Fatalf("Marshal cleanEv: %v", err)
	}
	var gotEv v1.Event
	if err := devicesec.UnmarshalKnown(rawEv, &gotEv); err != nil {
		t.Fatalf("UnmarshalKnown cleanEv: %v", err)
	}
	if devicesec.HasUnknownFields(&gotEv) {
		t.Fatal("cleanEv unexpectedly reported unknown fields")
	}

	// Top-level unknown field.
	var topBad v1.Event
	if err := devicesec.UnmarshalKnown(appendUnknownVarint(rawEv, 999, 1), &topBad); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("top-level unknown err = %v, want ErrInvalid", err)
	}
	if !devicesec.HasUnknownFields(&topBad) {
		t.Fatal("expected HasUnknownFields=true on topBad")
	}

	// Singular nested Timestamp unknown field.
	rawTS, _ := proto.Marshal(&timestamppb.Timestamp{Seconds: 100})
	rawTSUnknown := appendUnknownVarint(rawTS, 10, 1)
	var tsBad timestamppb.Timestamp
	if err := proto.Unmarshal(rawTSUnknown, &tsBad); err != nil || !devicesec.HasUnknownFields(&tsBad) {
		t.Fatalf("expected Timestamp HasUnknownFields=true (err=%v)", err)
	}
	nestedEvBytes, _ := proto.Marshal(&v1.Event{Seq: 1, SessionId: "s-1"})
	nestedEvBytes = protowire.AppendTag(nestedEvBytes, 3, protowire.BytesType) // Event.time = field 3
	nestedEvBytes = protowire.AppendBytes(nestedEvBytes, rawTSUnknown)
	var nestedBad v1.Event
	if err := devicesec.UnmarshalKnown(nestedEvBytes, &nestedBad); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("nested Timestamp unknown err = %v, want ErrInvalid", err)
	}

	// Repeated message unknown field (Session.machine_replacements = field 34).
	rawProof, _ := proto.Marshal(&v1.MachineReplacementProof{Approval: []byte("a")})
	rawProofUnknown := appendUnknownVarint(rawProof, 77, 1)
	sessBytes, _ := proto.Marshal(&v1.Session{Id: "s-1"})
	sessBytes = protowire.AppendTag(sessBytes, 34, protowire.BytesType)
	sessBytes = protowire.AppendBytes(sessBytes, rawProofUnknown)
	var listBad v1.Session
	if err := devicesec.UnmarshalKnown(sessBytes, &listBad); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("repeated message unknown err = %v, want ErrInvalid", err)
	}

	// Additional repeated message unknown field (ProjectPrefs.projects = field 2, repeated ProjectPref).
	rawPref, _ := proto.Marshal(&v1.ProjectPref{Path: "/repo"})
	rawPrefUnknown := appendUnknownVarint(rawPref, 88, 1)
	var prefsBytes []byte
	prefsBytes = protowire.AppendTag(prefsBytes, 2, protowire.BytesType)
	prefsBytes = protowire.AppendBytes(prefsBytes, rawPrefUnknown)
	var prefsBad v1.ProjectPrefs
	if err := devicesec.UnmarshalKnown(prefsBytes, &prefsBad); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("ProjectPrefs repeated message unknown err = %v, want ErrInvalid", err)
	}

	// Genuine map<string, SubMsg> value message unknown field (covers f.IsMap() branch).
	mapFDP := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("test_map_known.proto"),
		Package: proto.String("test.known"),
		Syntax:  proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("SubMsg"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("label"),
						Number: proto.Int32(1),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
				},
			},
			{
				Name: proto.String("Holder"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto.String("items"),
						Number:   proto.Int32(1),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
						TypeName: proto.String(".test.known.Holder.ItemsEntry"),
					},
				},
				NestedType: []*descriptorpb.DescriptorProto{
					{
						Name:    proto.String("ItemsEntry"),
						Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
						Field: []*descriptorpb.FieldDescriptorProto{
							{
								Name:   proto.String("key"),
								Number: proto.Int32(1),
								Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
								Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
							},
							{
								Name:     proto.String("value"),
								Number:   proto.Int32(2),
								Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
								Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
								TypeName: proto.String(".test.known.SubMsg"),
							},
						},
					},
				},
			},
		},
	}
	fd, err := protodesc.NewFile(mapFDP, nil)
	if err != nil {
		t.Fatalf("protodesc.NewFile: %v", err)
	}
	holderDesc := fd.Messages().ByName("Holder")
	if !holderDesc.Fields().ByName("items").IsMap() {
		t.Fatal("expected Holder.items to be a protobuf map field")
	}

	var cleanSub []byte
	cleanSub = protowire.AppendTag(cleanSub, 1, protowire.BytesType)
	cleanSub = protowire.AppendString(cleanSub, "ok")

	var cleanEntry []byte
	cleanEntry = protowire.AppendTag(cleanEntry, 1, protowire.BytesType)
	cleanEntry = protowire.AppendString(cleanEntry, "k1")
	cleanEntry = protowire.AppendTag(cleanEntry, 2, protowire.BytesType)
	cleanEntry = protowire.AppendBytes(cleanEntry, cleanSub)

	var cleanHolderBytes []byte
	cleanHolderBytes = protowire.AppendTag(cleanHolderBytes, 1, protowire.BytesType)
	cleanHolderBytes = protowire.AppendBytes(cleanHolderBytes, cleanEntry)

	cleanHolder := dynamicpb.NewMessage(holderDesc)
	if err := devicesec.UnmarshalKnown(cleanHolderBytes, cleanHolder); err != nil {
		t.Fatalf("clean map value UnmarshalKnown err = %v", err)
	}
	if devicesec.HasUnknownFields(cleanHolder) {
		t.Fatal("clean map holder unexpectedly reported unknown fields")
	}

	badSub := appendUnknownVarint(cleanSub, 88, 1)
	var badEntry []byte
	badEntry = protowire.AppendTag(badEntry, 1, protowire.BytesType)
	badEntry = protowire.AppendString(badEntry, "k1")
	badEntry = protowire.AppendTag(badEntry, 2, protowire.BytesType)
	badEntry = protowire.AppendBytes(badEntry, badSub)

	var badHolderBytes []byte
	badHolderBytes = protowire.AppendTag(badHolderBytes, 1, protowire.BytesType)
	badHolderBytes = protowire.AppendBytes(badHolderBytes, badEntry)

	badHolder := dynamicpb.NewMessage(holderDesc)
	if err := devicesec.UnmarshalKnown(badHolderBytes, badHolder); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("map value unknown err = %v, want ErrInvalid", err)
	}
	if !devicesec.HasUnknownFields(badHolder) {
		t.Fatal("expected HasUnknownFields=true on map value with unknown field")
	}
}
