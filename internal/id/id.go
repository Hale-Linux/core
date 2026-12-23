// Package id makes identifiers that sort by the time they were made.
package id

import (
	"crypto/rand"
	"sync"
	"time"
)

const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var (
	mu   sync.Mutex
	last [16]byte
)

// New returns a ULID: 48 bits of time and 80 random bits. Two made in the same
// millisecond still sort in the order they were made.
func New() string { return at(time.Now()) }

func at(t time.Time) string {
	mu.Lock()
	defer mu.Unlock()
	var b [16]byte
	ms := uint64(t.UnixMilli())
	for i := range 6 {
		b[i] = byte(ms >> (40 - 8*i))
	}
	if [6]byte(b[:6]) == [6]byte(last[:6]) {
		b = last
		for i := 15; i > 5; i-- {
			b[i]++
			if b[i] != 0 {
				break
			}
		}
	} else {
		rand.Read(b[6:])
		b[6] &= 0x7f // room to count up inside one millisecond
	}
	last = b
	return encode(b)
}

func encode(b [16]byte) string {
	var out [26]byte
	// 128 bits in groups of five, the first group holds three.
	var acc uint32
	bits := 2 // two leading zero bits make 130
	n := 0
	for _, v := range b {
		acc = acc<<8 | uint32(v)
		bits += 8
		for bits >= 5 {
			bits -= 5
			out[n] = alphabet[acc>>bits&31]
			n++
		}
	}
	return string(out[:])
}

// Valid reports whether s looks like an identifier made by New. It keeps
// anything else out of file names, unit names and log lines.
func Valid(s string) bool {
	if len(s) != 26 || s[0] > '7' {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'A' || c > 'Z' || c == 'I' || c == 'L' || c == 'O' || c == 'U') {
			return false
		}
	}
	return true
}
