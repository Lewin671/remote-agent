package devicesec_test

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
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

func appendUnknownBytes(b []byte, fieldNum protowire.Number, payload []byte) []byte {
	out := append([]byte(nil), b...)
	out = protowire.AppendTag(out, fieldNum, protowire.BytesType)
	out = protowire.AppendBytes(out, payload)
	return out
}

func TestTrustRootsRemainStrictAgainstUnknownFields(t *testing.T) {
	approverPriv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x11}, ed25519.SeedSize))
	approverPub := approverPriv.Public().(ed25519.PublicKey)
	candPriv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x22}, ed25519.SeedSize))
	candPub := candPriv.Public().(ed25519.PublicKey)
	pairingPriv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x33}, ed25519.SeedSize))
	pairingPub := pairingPriv.Public().(ed25519.PublicKey)

	approverID := devicesec.ID(approverPub)
	pairingID := devicesec.ID(pairingPub)

	// 1. v1.Envelope and v1.Header projection remain fail-closed.
	sec := bytes.Repeat([]byte{0x44}, 32)
	seed := bytes.Repeat([]byte{0x55}, 32)
	hdr := devicesec.Header{
		Account:      approverID,
		Domain:       devicesec.Digest("proto-known-domain", []byte{1}),
		Epoch:        1,
		State:        devicesec.Digest("proto-known-state", []byte{1}),
		ContentEpoch: 1,
		Sender:       approverID,
		Kind:         devicesec.Event.Kind(),
		Purpose:      devicesec.Event,
		Machine:      approverID,
		Session:      "sess-1",
		Seq:          1,
	}
	plain := []byte{0x08, 0x01}
	hb, key, nonce, err := devicesec.PrepareCiphertext(sec, seed, hdr, len(plain), bytes.NewReader(bytes.Repeat([]byte{0x66}, 12)))
	if err != nil {
		t.Fatalf("PrepareCiphertext: %v", err)
	}
	blk, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(blk)
	ct, originMsg, err := devicesec.AssembleCiphertext(hb, nonce, aead.Seal(nil, nonce, plain, hb))
	if err != nil {
		t.Fatalf("AssembleCiphertext: %v", err)
	}
	ct.Origin = ed25519.Sign(approverPriv, originMsg)
	cleanEnv, err := devicesec.ToProtoEnvelope(ct)
	if err != nil {
		t.Fatalf("ToProtoEnvelope: %v", err)
	}
	if _, err := devicesec.FromProtoEnvelope(cleanEnv); err != nil {
		t.Fatalf("clean FromProtoEnvelope: %v", err)
	}

	rawEnv, _ := proto.Marshal(cleanEnv)
	var envWithUnknown v1.Envelope
	if err := proto.Unmarshal(appendUnknownVarint(rawEnv, 999, 1), &envWithUnknown); err != nil {
		t.Fatalf("proto.Unmarshal envWithUnknown: %v", err)
	}
	if _, err := devicesec.FromProtoEnvelope(&envWithUnknown); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("outer Envelope unknown field err = %v, want ErrInvalid", err)
	}

	envBadProj := proto.CloneOf(cleanEnv)
	envBadProj.Header = appendUnknownVarint(cleanEnv.Header, 999, 1)
	if _, err := devicesec.FromProtoEnvelope(envBadProj); !errors.Is(err, devicesec.ErrUntrusted) {
		t.Fatalf("Header projection unknown field err = %v, want ErrUntrusted", err)
	}

	// 2. v1.PairApproval remains fail-closed even with a valid Ed25519 signature.
	approval := &v1.PairApproval{
		AccountId:                approverID,
		PairingId:                pairingID,
		ApproverDeviceId:         approverID,
		ApproverPublicKey:        approverPub,
		CandidateDevicePublicKey: candPub,
		CandidateKind:            v1.DeviceKind_DEVICE_KIND_MACHINE,
		Nonce:                    bytes.Repeat([]byte{0x77}, 16),
		ExpiresMs:                1_800_000_000_000,
	}
	signApproval := func(raw []byte) []byte {
		msg := append([]byte(devicesec.PairApprovalContext), raw...)
		return ed25519.Sign(approverPriv, msg)
	}
	cleanApprovalRaw, _ := proto.Marshal(approval)
	if _, err := devicesec.VerifyPairApproval(cleanApprovalRaw, signApproval(cleanApprovalRaw)); err != nil {
		t.Fatalf("clean VerifyPairApproval: %v", err)
	}
	unknownApprovalRaw := appendUnknownVarint(cleanApprovalRaw, 999, 1)
	if _, err := devicesec.VerifyPairApproval(unknownApprovalRaw, signApproval(unknownApprovalRaw)); !errors.Is(err, devicesec.ErrPairApproval) {
		t.Fatalf("PairApproval unknown field err = %v, want ErrPairApproval", err)
	}

	// 3. v1.MachineReplacementProof remains fail-closed.
	cleanProofRaw, _ := proto.Marshal(&v1.MachineReplacementProof{
		Approval:  cleanApprovalRaw,
		Signature: signApproval(cleanApprovalRaw),
	})
	var proofWithUnknown v1.MachineReplacementProof
	if err := proto.Unmarshal(appendUnknownVarint(cleanProofRaw, 999, 1), &proofWithUnknown); err != nil {
		t.Fatalf("proto.Unmarshal proofWithUnknown: %v", err)
	}
	if _, err := devicesec.MachineReplacementOrigins(approverID, devicesec.ID(candPub), nil, []*v1.MachineReplacementProof{&proofWithUnknown}); !errors.Is(err, devicesec.ErrPairApproval) {
		t.Fatalf("MachineReplacementProof unknown field err = %v, want ErrPairApproval", err)
	}
}

func TestValidateAndDecodeBodyForwardCompatibleUnknownFields(t *testing.T) {
	mustBytes := func(m proto.Message) []byte {
		b, err := proto.Marshal(m)
		if err != nil {
			t.Fatalf("proto.Marshal(%T): %v", m, err)
		}
		return b
	}

	// 1. Event (top-level + nested Timestamp unknown fields).
	tsRaw := appendUnknownVarint(mustBytes(&timestamppb.Timestamp{Seconds: 123}), 10, 1)
	evRaw := mustBytes(&v1.Event{
		Seq:       7,
		SessionId: "sess-fw",
		Kind:      &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "hi"}},
	})
	evRaw = appendUnknownBytes(evRaw, 3, tsRaw) // Event.time = field 3
	evRaw = appendUnknownVarint(evRaw, 999, 1)
	evHdr := devicesec.Header{Purpose: devicesec.Event, Machine: "0123456789abcdef0123456789abcdef", Session: "sess-fw", Seq: 7}
	gotEvAny, _, err := devicesec.ValidateAndDecodeBody(evHdr, evRaw)
	if err != nil {
		t.Fatalf("Event with unknown fields err = %v", err)
	}
	if gotEv := gotEvAny.(*v1.Event); gotEv.GetUserMessage().GetText() != "hi" || !devicesec.HasUnknownFields(gotEv) {
		t.Fatalf("Event known/unknown fields not preserved: %+v", gotEv)
	}
	// Structural check still enforced on Event.
	badEvHdr := evHdr
	badEvHdr.Seq = 8
	if _, _, err := devicesec.ValidateAndDecodeBody(badEvHdr, evRaw); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("Event mismatched Seq err = %v, want ErrInvalid", err)
	}
	if _, _, err := devicesec.ValidateAndDecodeBody(evHdr, []byte{0x80}); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("Event malformed wire err = %v, want ErrInvalid", err)
	}

	// 2. SessionMeta.
	sessRaw := appendUnknownVarint(mustBytes(&v1.Session{Id: "sess-fw", Title: "t"}), 999, 1)
	sessHdr := devicesec.Header{Purpose: devicesec.SessionMeta, Machine: "0123456789abcdef0123456789abcdef", Session: "sess-fw", Seq: 1}
	if _, _, err := devicesec.ValidateAndDecodeBody(sessHdr, sessRaw); err != nil {
		t.Fatalf("SessionMeta with unknown field err = %v", err)
	}
	badSessHdr := sessHdr
	badSessHdr.Session = "other"
	if _, _, err := devicesec.ValidateAndDecodeBody(badSessHdr, sessRaw); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("SessionMeta mismatched Session err = %v, want ErrInvalid", err)
	}

	// 3. MachineMeta (top-level + nested MachineCapabilities unknown fields).
	capsRaw := appendUnknownVarint(mustBytes(&v1.MachineCapabilities{FileUpload: true}), 99, 1)
	mmRaw := mustBytes(&v1.MachineMeta{Hostname: "box", ProtocolVersion: 18})
	mmRaw = appendUnknownBytes(mmRaw, 10, capsRaw) // MachineMeta.capabilities = field 10
	mmRaw = appendUnknownVarint(mmRaw, 999, 1)
	mmHdr := devicesec.Header{Purpose: devicesec.MachineMeta, Machine: "0123456789abcdef0123456789abcdef", Seq: 1}
	gotMMAny, _, err := devicesec.ValidateAndDecodeBody(mmHdr, mmRaw)
	if err != nil {
		t.Fatalf("MachineMeta with unknown fields err = %v", err)
	}
	if gotMM := gotMMAny.(*v1.MachineMeta); !gotMM.GetCapabilities().GetFileUpload() || !devicesec.HasUnknownFields(gotMM) {
		t.Fatalf("MachineMeta capabilities/unknowns not preserved: %+v", gotMM)
	}

	// 4. Command: known Kind with unknown field, unknown future oneof branch, and invalid empty Command.
	cmdHdr := devicesec.Header{Purpose: devicesec.Command, Machine: "0123456789abcdef0123456789abcdef", Request: "req-0123456789abcdef"}
	knownCmdRaw := appendUnknownVarint(mustBytes(&v1.Command{ProtocolVersion: 18, Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}}), 999, 1)
	gotKnownCmd, _, err := devicesec.ValidateAndDecodeBody(cmdHdr, knownCmdRaw)
	if err != nil || !devicesec.IsReadOnlyCommand(gotKnownCmd.(*v1.Command)) {
		t.Fatalf("known Command with unknown field err = %v", err)
	}

	futureCmdRaw := appendUnknownBytes(mustBytes(&v1.Command{ProtocolVersion: 18}), 999, []byte{0x0a, 0x06, 'f', 'u', 't', 'u', 'r', 'e'})
	gotFutureCmdAny, _, err := devicesec.ValidateAndDecodeBody(cmdHdr, futureCmdRaw)
	if err != nil {
		t.Fatalf("future unknown Command oneof err = %v", err)
	}
	gotFutureCmd := gotFutureCmdAny.(*v1.Command)
	if gotFutureCmd.Kind != nil || devicesec.IsReadOnlyCommand(gotFutureCmd) {
		t.Fatalf("future unknown Command should have Kind==nil and IsReadOnlyCommand==false: %+v", gotFutureCmd)
	}
	if _, _, err := devicesec.ValidateAndDecodeBody(cmdHdr, mustBytes(&v1.Command{ProtocolVersion: 18})); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("empty Command without Kind or unknowns err = %v, want ErrInvalid", err)
	}
	if _, _, err := devicesec.ValidateAndDecodeBody(cmdHdr, appendUnknownBytes(nil, 999, []byte{0x08, 0x01})); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("Command with ProtocolVersion==0 err = %v, want ErrInvalid", err)
	}

	// 5. CommandResult, TerminalFrame, NotifyContent, ImagePayload, ProjectPrefs, DeviceMeta.
	resHdr := devicesec.Header{Purpose: devicesec.Result, Machine: "0123456789abcdef0123456789abcdef", Request: "req-0123456789abcdef"}
	if _, _, err := devicesec.ValidateAndDecodeBody(resHdr, appendUnknownVarint(mustBytes(&v1.CommandResult{Outcome: "executed", Reason: "ok"}), 999, 1)); err != nil {
		t.Fatalf("CommandResult with unknown field err = %v", err)
	}

	termHdr := devicesec.Header{Purpose: devicesec.TerminalOutput, Machine: "0123456789abcdef0123456789abcdef", Session: "term-1", Seq: 1}
	if _, _, err := devicesec.ValidateAndDecodeBody(termHdr, appendUnknownVarint(mustBytes(&v1.TerminalFrame{Kind: &v1.TerminalFrame_Output{Output: []byte("ls\n")}}), 999, 1)); err != nil {
		t.Fatalf("TerminalFrame with unknown field err = %v", err)
	}
	if _, _, err := devicesec.ValidateAndDecodeBody(termHdr, appendUnknownVarint(mustBytes(&v1.TerminalFrame{Kind: &v1.TerminalFrame_Input{Input: []byte("ls\n")}}), 999, 1)); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("TerminalOutput with Input kind err = %v, want ErrInvalid", err)
	}

	notifyHdr := devicesec.Header{Purpose: devicesec.Notify, Machine: "0123456789abcdef0123456789abcdef", Session: "s-1", Request: "notify-req-123456"}
	if _, _, err := devicesec.ValidateAndDecodeBody(notifyHdr, appendUnknownVarint(mustBytes(&v1.NotifyContent{
		MachineId: "0123456789abcdef0123456789abcdef",
		SessionId: "s-1",
		Kind:      v1.NotifyKind_NOTIFY_KIND_TURN_ENDED,
		Title:     "Done",
	}), 999, 1)); err != nil {
		t.Fatalf("NotifyContent with unknown field err = %v", err)
	}
	if _, _, err := devicesec.ValidateAndDecodeBody(notifyHdr, appendUnknownVarint(mustBytes(&v1.NotifyContent{
		MachineId: "0123456789abcdef0123456789abcdef",
		SessionId: "wrong-session",
		Kind:      v1.NotifyKind_NOTIFY_KIND_TURN_ENDED,
	}), 999, 1)); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("NotifyContent mismatched SessionId err = %v, want ErrInvalid", err)
	}

	imgHdr := devicesec.Header{Purpose: devicesec.Image, Machine: "0123456789abcdef0123456789abcdef", Session: "s-1", Request: "img-req-012345678"}
	if _, _, err := devicesec.ValidateAndDecodeBody(imgHdr, appendUnknownVarint(mustBytes(&v1.ImagePayload{Format: v1.ImageFormat_IMAGE_FORMAT_PNG, Data: []byte{1}}), 999, 1)); err != nil {
		t.Fatalf("ImagePayload with unknown field err = %v", err)
	}

	prefsHdr := devicesec.Header{Purpose: devicesec.Prefs, Request: "project-prefs", Seq: 1}
	prefItemRaw := appendUnknownVarint(mustBytes(&v1.ProjectPref{Path: "/repo"}), 88, 1)
	prefsRaw := appendUnknownBytes(mustBytes(&v1.ProjectPrefs{Schema: 1}), 2, prefItemRaw)
	prefsRaw = appendUnknownVarint(prefsRaw, 999, 1)
	gotPrefsAny, _, err := devicesec.ValidateAndDecodeBody(prefsHdr, prefsRaw)
	if err != nil || !devicesec.HasUnknownFields(gotPrefsAny.(*v1.ProjectPrefs)) {
		t.Fatalf("ProjectPrefs with unknown fields err = %v", err)
	}
	if _, _, err := devicesec.ValidateAndDecodeBody(prefsHdr, appendUnknownVarint(mustBytes(&v1.ProjectPrefs{Schema: 2}), 999, 1)); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("ProjectPrefs Schema!=1 err = %v, want ErrInvalid", err)
	}

	dmHdr := devicesec.Header{Purpose: devicesec.DeviceMeta, Seq: 1}
	if _, _, err := devicesec.ValidateAndDecodeBody(dmHdr, appendUnknownVarint(mustBytes(&v1.DeviceMeta{Name: "Pixel"}), 999, 1)); err != nil {
		t.Fatalf("DeviceMeta with unknown field err = %v", err)
	}

	snapHdr := devicesec.Header{Purpose: devicesec.PurposeSessionSnapshot, Machine: "0123456789abcdef0123456789abcdef", Session: "s-1", Seq: 250}
	if _, _, err := devicesec.ValidateAndDecodeBody(snapHdr, appendUnknownVarint(mustBytes(&v1.SessionHistorySnapshot{ThroughSeq: 250}), 999, 1)); err != nil {
		t.Fatalf("SessionHistorySnapshot with unknown field err = %v", err)
	}
	if _, _, err := devicesec.ValidateAndDecodeBody(snapHdr, mustBytes(&v1.SessionHistorySnapshot{ThroughSeq: 251})); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("SessionHistorySnapshot mismatched ThroughSeq err = %v, want ErrInvalid", err)
	}
	if _, _, err := devicesec.ValidateAndDecodeBody(devicesec.Header{Purpose: devicesec.PurposeSessionSnapshot, Machine: "0123456789abcdef0123456789abcdef", Session: "", Seq: 250}, mustBytes(&v1.SessionHistorySnapshot{ThroughSeq: 250})); !errors.Is(err, devicesec.ErrInvalid) {
		t.Fatalf("SessionHistorySnapshot empty Session err = %v, want ErrInvalid", err)
	}
}
