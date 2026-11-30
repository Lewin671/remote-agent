package devicesec

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// HasUnknownFields reports whether m or any reachable nested message (singular,
// repeated, or map value) carries unknown protobuf fields.
func HasUnknownFields(m proto.Message) bool {
	if m == nil {
		return false
	}
	r := m.ProtoReflect()
	if !r.IsValid() {
		return false
	}
	return !protoKnown(r)
}

// UnmarshalKnown unmarshals b into m and rejects any unknown fields recursively.
func UnmarshalKnown(b []byte, m proto.Message) error {
	if m == nil || !m.ProtoReflect().IsValid() {
		return ErrInvalid
	}
	if err := proto.Unmarshal(b, m); err != nil {
		return err
	}
	if !protoKnown(m.ProtoReflect()) {
		return ErrInvalid
	}
	return nil
}

func protoKnown(m protoreflect.Message) bool {
	if len(m.GetUnknown()) != 0 {
		return false
	}
	ok := true
	m.Range(func(f protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if f.IsMap() {
			if f.MapValue().Message() != nil {
				v.Map().Range(func(_ protoreflect.MapKey, mv protoreflect.Value) bool {
					ok = protoKnown(mv.Message())
					return ok
				})
			}
		} else if f.IsList() {
			if f.Message() != nil {
				l := v.List()
				for i := 0; i < l.Len() && ok; i++ {
					ok = protoKnown(l.Get(i).Message())
				}
			}
		} else if f.Message() != nil {
			ok = protoKnown(v.Message())
		}
		return ok
	})
	return ok
}
