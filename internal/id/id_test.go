package id

import (
	"testing"
	"time"
)

func TestNewSortsAndIsValid(t *testing.T) {
	prev := ""
	for range 5000 {
		s := New()
		if !Valid(s) {
			t.Fatalf("%q is not valid", s)
		}
		if s <= prev {
			t.Fatalf("%q does not sort after %q", s, prev)
		}
		prev = s
	}
}

func TestEncodeKnownValue(t *testing.T) {
	// The example of the ULID specification.
	b := [16]byte{0x01, 0x56, 0x3E, 0x3A, 0xB5, 0xD3, 0xD6, 0x76, 0x4C, 0x61, 0xEF, 0xB9, 0x93, 0x02, 0xBD, 0x5B}
	if got := encode(b); got != "01ARZ3NDEKTSV4RRFFQ69G5FAV" {
		t.Fatalf("got %s", got)
	}
	if a, b := at(time.UnixMilli(1)), at(time.UnixMilli(1<<40)); a >= b {
		t.Fatalf("%s must sort before %s", a, b)
	}
}

func TestValidRejects(t *testing.T) {
	for _, s := range []string{"", "x", "../../../../../../etc/passw", "01ARZ3NDEKTSV4RRFFQ69G5FA\n", "81ARZ3NDEKTSV4RRFFQ69G5FAV", "01arz3ndektsv4rrffq69g5fav"} {
		if Valid(s) {
			t.Errorf("%q must not be valid", s)
		}
	}
}
