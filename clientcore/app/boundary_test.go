package app

import (
	"sort"
	"strings"
	"testing"

	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

const (
	coreProtoPkg = protoreflect.FullName("remoteagent.core.v1")
	wireProtoPkg = protoreflect.FullName("remoteagent.v1")
)

// Pure top-level domain/identity enums from remoteagent.v1 that remoteagent.core.v1
// is permitted to reuse directly (docs/architecture.md §5 壳的两层职责边界).
// Nested enums inside wire RPC messages (e.g. GetRecoveryContextResponse.Phase)
// are never allowed here.
var allowedWireEnums = map[protoreflect.FullName]bool{
	"remoteagent.v1.Agent":                  true,
	"remoteagent.v1.ApprovalMode":           true,
	"remoteagent.v1.SendMode":               true,
	"remoteagent.v1.PlanChoice":             true,
	"remoteagent.v1.ToolKind":               true,
	"remoteagent.v1.ToolBackground":         true,
	"remoteagent.v1.TurnOutcome":            true,
	"remoteagent.v1.DeviceKind":             true,
	"remoteagent.v1.UsageRangePreset":       true,
	"remoteagent.v1.UsageBucketGranularity": true,
	"remoteagent.v1.UsageSourceState":       true,
	"remoteagent.v1.ImageFormat":            true,
	"remoteagent.v1.NotifyKind":             true,
}

func shortWireName(d protoreflect.Descriptor) string {
	return "v1." + strings.TrimPrefix(string(d.FullName()), string(wireProtoPkg)+".")
}

// scanCoreWireReferences walks all reachable remoteagent.core.v1 messages starting
// from roots and returns every field referencing a remoteagent.v1 message or
// non-whitelisted enum, mapped to one example traversal path from a root.
func scanCoreWireReferences(roots []protoreflect.MessageDescriptor) map[string]string {
	violations := map[string]string{}
	visited := map[protoreflect.FullName]bool{}

	record := func(edge, path string) {
		if _, exists := violations[edge]; !exists {
			violations[edge] = path
		}
	}

	var walk func(md protoreflect.MessageDescriptor, path string)
	walk = func(md protoreflect.MessageDescriptor, path string) {
		if md == nil || md.ParentFile().Package() != coreProtoPkg {
			return
		}
		if visited[md.FullName()] {
			return
		}
		visited[md.FullName()] = true

		fields := md.Fields()
		for i := 0; i < fields.Len(); i++ {
			fd := fields.Get(i)
			fieldPath := path + "." + string(fd.Name())

			checkField := func(f protoreflect.FieldDescriptor) {
				switch f.Kind() {
				case protoreflect.MessageKind, protoreflect.GroupKind:
					target := f.Message()
					if target == nil {
						return
					}
					if target.FullName() == "google.protobuf.Any" {
						edge := string(md.Name()) + "." + string(fd.Name()) + " -> google.protobuf.Any"
						record(edge, fieldPath)
						return
					}
					switch target.ParentFile().Package() {
					case wireProtoPkg:
						edge := string(md.Name()) + "." + string(fd.Name()) + " -> " + shortWireName(target)
						record(edge, fieldPath)
					case coreProtoPkg:
						walk(target, fieldPath)
					}
				case protoreflect.EnumKind:
					ed := f.Enum()
					if ed == nil || ed.ParentFile().Package() != wireProtoPkg {
						return
					}
					_, isTopLevel := ed.Parent().(protoreflect.FileDescriptor)
					if !isTopLevel || !allowedWireEnums[ed.FullName()] {
						edge := string(md.Name()) + "." + string(fd.Name()) + " -> " + shortWireName(ed)
						record(edge, fieldPath)
					}
				}
			}

			if fd.IsMap() {
				checkField(fd.MapKey())
				checkField(fd.MapValue())
			} else {
				checkField(fd)
			}
		}
	}

	for _, root := range roots {
		walk(root, string(root.Name()))
	}
	return violations
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// TestCoreContractWireBoundary enforces the shell/core contract boundary
// (docs/architecture.md §5 壳的两层职责边界):
//   - Zero remoteagent.v1 messages or disallowed enums may be reachable from
//     Screen, ViewModel, Event, Effect, EffectBatch, PersistedDraftRecord,
//     PersistedOutboxRecord, or any standalone message defined under
//     remoteagent.core.v1.
func TestCoreContractWireBoundary(t *testing.T) {
	roots := []protoreflect.MessageDescriptor{
		(&corev1.Screen{}).ProtoReflect().Descriptor(),
		(&corev1.ViewModel{}).ProtoReflect().Descriptor(),
		(&corev1.Event{}).ProtoReflect().Descriptor(),
		(&corev1.Effect{}).ProtoReflect().Descriptor(),
		(&corev1.EffectBatch{}).ProtoReflect().Descriptor(),
		(&corev1.PersistedDraftRecord{}).ProtoReflect().Descriptor(),
		(&corev1.PersistedOutboxRecord{}).ProtoReflect().Descriptor(),
	}
	var appendNested func(mds protoreflect.MessageDescriptors)
	appendNested = func(mds protoreflect.MessageDescriptors) {
		for i := 0; i < mds.Len(); i++ {
			md := mds.Get(i)
			if !md.IsMapEntry() {
				roots = append(roots, md)
			}
			appendNested(md.Messages())
		}
	}
	var coreFiles []protoreflect.FileDescriptor
	protoregistry.GlobalFiles.RangeFilesByPackage(coreProtoPkg, func(fd protoreflect.FileDescriptor) bool {
		coreFiles = append(coreFiles, fd)
		return true
	})
	sort.Slice(coreFiles, func(a, b int) bool { return coreFiles[a].Path() < coreFiles[b].Path() })
	if len(coreFiles) == 0 {
		t.Fatalf("expected registered descriptors for %s", coreProtoPkg)
	}
	for _, fd := range coreFiles {
		appendNested(fd.Messages())
	}

	found := scanCoreWireReferences(roots)
	for _, edge := range sortedKeys(found) {
		t.Errorf("forbidden remoteagent.v1 reference in core contract: %q (path: %s)", edge, found[edge])
	}

	// Reject unused remoteagent.v1 imports in remoteagent.core.v1 files.
	for _, fd := range coreFiles {
		usedWireFiles := map[string]bool{}
		var markFileRefs func(mds protoreflect.MessageDescriptors)
		markFileRefs = func(mds protoreflect.MessageDescriptors) {
			for i := 0; i < mds.Len(); i++ {
				md := mds.Get(i)
				fields := md.Fields()
				for j := 0; j < fields.Len(); j++ {
					f := fields.Get(j)
					check := func(fd2 protoreflect.FieldDescriptor) {
						switch fd2.Kind() {
						case protoreflect.MessageKind, protoreflect.GroupKind:
							if t := fd2.Message(); t != nil && t.ParentFile().Package() == wireProtoPkg {
								usedWireFiles[t.ParentFile().Path()] = true
							}
						case protoreflect.EnumKind:
							if e := fd2.Enum(); e != nil && e.ParentFile().Package() == wireProtoPkg {
								usedWireFiles[e.ParentFile().Path()] = true
							}
						}
					}
					if f.IsMap() {
						check(f.MapKey())
						check(f.MapValue())
					} else {
						check(f)
					}
				}
				markFileRefs(md.Messages())
			}
		}
		markFileRefs(fd.Messages())
		imps := fd.Imports()
		for i := 0; i < imps.Len(); i++ {
			imp := imps.Get(i)
			if imp.Package() == wireProtoPkg && !usedWireFiles[imp.Path()] {
				t.Errorf("%s has unused wire import %s", fd.Path(), imp.Path())
			}
		}
	}
}

func TestCoreContractWireBoundaryGuardEnforcement(t *testing.T) {
	wireFile := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("remoteagent/v1/fake.proto"),
		Package: proto.String("remoteagent.v1"),
		Syntax:  proto.String("proto3"),
		EnumType: []*descriptorpb.EnumDescriptorProto{
			{
				Name: proto.String("Agent"),
				Value: []*descriptorpb.EnumValueDescriptorProto{
					{Name: proto.String("AGENT_UNSPECIFIED"), Number: proto.Int32(0)},
				},
			},
			{
				Name: proto.String("UnlistedEnum"),
				Value: []*descriptorpb.EnumValueDescriptorProto{
					{Name: proto.String("UNLISTED_ENUM_UNSPECIFIED"), Number: proto.Int32(0)},
				},
			},
		},
		MessageType: []*descriptorpb.DescriptorProto{
			{Name: proto.String("WirePayload")},
			{
				Name: proto.String("FakeResponse"),
				EnumType: []*descriptorpb.EnumDescriptorProto{
					{
						Name: proto.String("Phase"),
						Value: []*descriptorpb.EnumValueDescriptorProto{
							{Name: proto.String("PHASE_UNSPECIFIED"), Number: proto.Int32(0)},
						},
					},
				},
			},
		},
	}
	coreFile := &descriptorpb.FileDescriptorProto{
		Name:       proto.String("remoteagent/core/v1/fake_view.proto"),
		Package:    proto.String("remoteagent.core.v1"),
		Syntax:     proto.String("proto3"),
		Dependency: []string{"remoteagent/v1/fake.proto"},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("FakeRoot"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto.String("allowed_agent"),
						Number:   proto.Int32(1),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum(),
						TypeName: proto.String(".remoteagent.v1.Agent"),
					},
					{
						Name:     proto.String("bad_msg"),
						Number:   proto.Int32(2),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
						TypeName: proto.String(".remoteagent.v1.WirePayload"),
					},
					{
						Name:     proto.String("bad_nested_enum"),
						Number:   proto.Int32(3),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum(),
						TypeName: proto.String(".remoteagent.v1.FakeResponse.Phase"),
					},
					{
						Name:     proto.String("bad_unlisted_enum"),
						Number:   proto.Int32(4),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum(),
						TypeName: proto.String(".remoteagent.v1.UnlistedEnum"),
					},
				},
			},
		},
	}
	files, err := protodesc.NewFiles(&descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{wireFile, coreFile},
	})
	if err != nil {
		t.Fatalf("protodesc.NewFiles: %v", err)
	}
	desc, err := files.FindDescriptorByName("remoteagent.core.v1.FakeRoot")
	if err != nil {
		t.Fatalf("FindDescriptorByName: %v", err)
	}

	found := scanCoreWireReferences([]protoreflect.MessageDescriptor{desc.(protoreflect.MessageDescriptor)})
	wantEdges := []string{
		"FakeRoot.bad_msg -> v1.WirePayload",
		"FakeRoot.bad_nested_enum -> v1.FakeResponse.Phase",
		"FakeRoot.bad_unlisted_enum -> v1.UnlistedEnum",
	}
	gotEdges := sortedKeys(found)
	if len(gotEdges) != len(wantEdges) {
		t.Fatalf("violations = %v, want %v", gotEdges, wantEdges)
	}
	for i := range wantEdges {
		if gotEdges[i] != wantEdges[i] {
			t.Fatalf("violations[%d] = %q, want %q", i, gotEdges[i], wantEdges[i])
		}
	}
}
