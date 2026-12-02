package peerwire

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestValidateMessageMatchesNormalizeVectors(t *testing.T) {
	if len(compiledSchemas) != len(schemaRules) {
		t.Fatalf("compiledSchemas count=%d want=%d", len(compiledSchemas), len(schemaRules))
	}
	data, err := os.ReadFile("../../testdata/transport/signal/scenarios.tsv")
	if err != nil {
		t.Fatalf("read scenarios: %v", err)
	}
	checked := 0
	for _, row := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		p := strings.Split(row, "\t")
		if p[0] != "SCHEMA" {
			continue
		}
		in := raw(p[2])
		_, normErr := NormalizeMessage(in, p[1])
		valErr := ValidateMessage(in, p[1])
		if (normErr == nil) != (valErr == nil) {
			t.Fatalf("schema %s input=%s: NormalizeMessage err=%v, ValidateMessage err=%v", p[1], p[2], normErr, valErr)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no SCHEMA vectors checked")
	}
}

func TestValidateMessageFragmentCases(t *testing.T) {
	validFrag := PB(
		B(1, bytes.Repeat([]byte{0xaa}, 16)),
		U(2, 0),
		U(3, 1),
		U(4, 1024),
		B(5, bytes.Repeat([]byte{0xbb}, 32)),
		U(6, 7),
		B(7, bytes.Repeat([]byte{0xcc}, 1024)),
	)
	cases := []struct {
		name string
		raw  []byte
	}{
		{"valid_fragment", validFrag},
		{"empty_fragment", nil},
		{"non_canonical_varint", []byte{0x10, 0x80, 0x00}},
		{"out_of_order_tags", append(PB(U(3, 1)), PB(U(2, 0))...)},
		{"duplicate_field", append(PB(U(2, 0)), PB(U(2, 1))...)},
		{"unknown_field", PB(U(99, 1))},
		{"wrong_wire_type", PB(U(1, 5))},
		{"u32_overflow", PB(U(2, 1<<32))},
		{"truncated_bytes", []byte{0x0a, 0x10, 0x01, 0x02}},
		{"oversized_fragment", make([]byte, 65537)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, normErr := NormalizeMessage(tc.raw, "Fragment")
			valErr := ValidateMessage(tc.raw, "Fragment")
			if (normErr == nil) != (valErr == nil) {
				t.Fatalf("Fragment %s: NormalizeMessage err=%v, ValidateMessage err=%v", tc.name, normErr, valErr)
			}
		})
	}
}

func TestValidateMessageZeroAllocs(t *testing.T) {
	validFrag := PB(
		B(1, bytes.Repeat([]byte{0xaa}, 16)),
		U(2, 0),
		U(3, 1),
		U(4, 16384),
		B(5, bytes.Repeat([]byte{0xbb}, 32)),
		U(6, 7),
		B(7, bytes.Repeat([]byte{0xcc}, 16384)),
	)
	allocs := testing.AllocsPerRun(1000, func() {
		if err := ValidateMessage(validFrag, "Fragment"); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("ValidateMessage(Fragment) allocated %.2f allocs/op, want 0", allocs)
	}
}

func BenchmarkValidateMessageFragment16K(b *testing.B) {
	validFrag := PB(
		B(1, bytes.Repeat([]byte{0xaa}, 16)),
		U(2, 0),
		U(3, 1),
		U(4, 16384),
		B(5, bytes.Repeat([]byte{0xbb}, 32)),
		U(6, 7),
		B(7, bytes.Repeat([]byte{0xcc}, 16384)),
	)
	b.ReportAllocs()
	for b.Loop() {
		if err := ValidateMessage(validFrag, "Fragment"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkNormalizeMessageFragment16K(b *testing.B) {
	validFrag := PB(
		B(1, bytes.Repeat([]byte{0xaa}, 16)),
		U(2, 0),
		U(3, 1),
		U(4, 16384),
		B(5, bytes.Repeat([]byte{0xbb}, 32)),
		U(6, 7),
		B(7, bytes.Repeat([]byte{0xcc}, 16384)),
	)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := NormalizeMessage(validFrag, "Fragment"); err != nil {
			b.Fatal(err)
		}
	}
}
