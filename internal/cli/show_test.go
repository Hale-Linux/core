package cli

import (
	"testing"

	"github.com/Hale-Linux/core/internal/api"
)

func TestWho(t *testing.T) {
	for want, a := range map[string]api.Asker{
		"Memo":            {Who: "Memo", Known: true},
		"Claude (Memo)":   {Who: "Memo", Known: true, Assistant: "Claude"},
		"x /home/deniz/x": {Who: "x", Path: "/home/deniz/x"},
	} {
		if got := who(a); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
