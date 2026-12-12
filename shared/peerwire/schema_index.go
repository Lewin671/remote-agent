package peerwire

import (
	"encoding/binary"
	"strings"
)

type fieldSpec struct {
	present     bool
	n           uint64
	kind        string
	subSchema   string
	repeated    bool
	numeric     bool
	isMsg       bool
	scalarLimit uint64
	itemLimit   int
	hasBounds   bool
	bounds      [2]uint64
}

type compiledSchema struct {
	name        string
	rules       []fieldSpec
	byTag       []fieldSpec
	maxKnownTag uint64
	limit       int
}

var compiledSchemas = make(map[string]*compiledSchema, 48)

func init() {
	initSchemaData()
	for name, rules := range schemaRules {
		limit := 65536
		if name == "LogicalFrame" {
			limit = 1 << 20
		}
		if name == "Candidate" {
			limit = 1024
		}
		var maxTag uint64
		for _, r := range rules {
			if r.N > maxTag {
				maxTag = r.N
			}
		}
		boundsMap := schemaBounds[name]
		cs := &compiledSchema{
			name:        name,
			rules:       make([]fieldSpec, 0, len(rules)),
			byTag:       make([]fieldSpec, maxTag+1),
			maxKnownTag: maxTag,
			limit:       limit,
		}
		for _, r := range rules {
			isMsg := strings.HasPrefix(r.Kind, "m")
			sub := ""
			if isMsg {
				sub = r.Kind[1:]
			}
			fs := fieldSpec{
				present:     true,
				n:           r.N,
				kind:        r.Kind,
				subSchema:   sub,
				repeated:    r.Repeated,
				numeric:     r.Kind != "b" && !isMsg,
				isMsg:       isMsg,
				scalarLimit: scalarLimit(r.Kind),
				itemLimit:   schemaLimit(name, r.N),
			}
			if b, ok := boundsMap[r.N]; ok {
				fs.hasBounds = true
				fs.bounds = b
			}
			cs.rules = append(cs.rules, fs)
			cs.byTag[r.N] = fs
		}
		compiledSchemas[name] = cs
	}
}

// readCanonicalUvarint reads a minimal (canonical) unsigned varint from b using
// a stack-allocated buffer, avoiding per-field heap allocations.
func readCanonicalUvarint(b []byte) (uint64, int, bool) {
	v, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, 0, false
	}
	var canonical [binary.MaxVarintLen64]byte
	m := binary.PutUvarint(canonical[:], v)
	if n != m {
		return 0, 0, false
	}
	for i := 0; i < n; i++ {
		if b[i] != canonical[i] {
			return 0, 0, false
		}
	}
	return v, n, true
}

// ValidateMessage verifies that raw conforms to the canonical wire encoding
// and schema rules of name without copying byte fields or re-encoding the
// message. It accepts and rejects the exact same inputs as NormalizeMessage.
func ValidateMessage(raw []byte, name string) error {
	return validateMessage(raw, name, "", 0)
}

func validateMessage(raw []byte, name, parent string, depth int) error {
	cs, ok := compiledSchemas[name]
	if !ok || depth > 8 || len(raw) > cs.limit {
		return ErrPacket
	}
	var stackCounts [32]int
	var counts []int
	if int(cs.maxKnownTag) < len(stackCounts) {
		counts = stackCounts[:cs.maxKnownTag+1]
	} else {
		counts = make([]int, cs.maxKnownTag+1)
	}
	allowUnknown := parent == "CapabilitySnapshot" && name == "MachineCapabilities"
	unknownCount := 0
	last := uint64(0)
	for len(raw) > 0 {
		tag, nread, ok := readCanonicalUvarint(raw)
		if !ok {
			return ErrPacket
		}
		raw = raw[nread:]
		n, wire := tag>>3, tag&7
		var r fieldSpec
		found := n <= cs.maxKnownTag && cs.byTag[n].present
		if found {
			r = cs.byTag[n]
		} else {
			if !allowUnknown || n <= cs.maxKnownTag || n > 1<<29-1 || (n >= 19000 && n <= 19999) || n < last || unknownCount >= 128 {
				return ErrPacket
			}
			unknownCount++
			last = n
			switch wire {
			case 0:
				_, k, ok := readCanonicalUvarint(raw)
				if !ok {
					return ErrPacket
				}
				raw = raw[k:]
			case 1:
				if len(raw) < 8 {
					return ErrPacket
				}
				raw = raw[8:]
			case 2:
				size, k, ok := readCanonicalUvarint(raw)
				if !ok {
					return ErrPacket
				}
				raw = raw[k:]
				if size > uint64(len(raw)) {
					return ErrPacket
				}
				raw = raw[size:]
			case 5:
				if len(raw) < 4 {
					return ErrPacket
				}
				raw = raw[4:]
			default:
				return ErrPacket
			}
			continue
		}
		if n < last || (!r.repeated && counts[n] != 0) {
			return ErrPacket
		}
		last = n
		if r.numeric && wire == 0 {
			v, k, ok := readCanonicalUvarint(raw)
			if !ok || v > r.scalarLimit {
				return ErrPacket
			}
			raw = raw[k:]
			counts[n]++
		} else if wire == 2 {
			size, k, ok := readCanonicalUvarint(raw)
			if !ok {
				return ErrPacket
			}
			raw = raw[k:]
			if size > uint64(len(raw)) {
				return ErrPacket
			}
			body := raw[:size]
			raw = raw[size:]
			if r.numeric {
				if !r.repeated {
					return ErrPacket
				}
				for len(body) > 0 {
					if counts[n] >= r.itemLimit {
						return ErrPacket
					}
					v, m, ok := readCanonicalUvarint(body)
					if !ok || v > r.scalarLimit {
						return ErrPacket
					}
					body = body[m:]
					counts[n]++
				}
			} else {
				if r.isMsg {
					if err := validateMessage(body, r.subSchema, name, depth+1); err != nil {
						return err
					}
				}
				counts[n]++
			}
		} else {
			return ErrPacket
		}
		if counts[n] > r.itemLimit {
			return ErrPacket
		}
	}
	return nil
}
