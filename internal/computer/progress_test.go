package computer

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/action"
)

// loud is a program that tells how far it is, when it is asked to.
func loud(script string, heard *[]string) action.Program {
	return action.Program{Name: "loud", Args: []string{"/bin/sh", "-c", script, "loud"}, ProgressOption: "--tell", Progress: func(line string) { *heard = append(*heard, line) }}
}

func TestProgressOfPrograms(t *testing.T) {
	for name, c := range map[string]struct {
		script string
		out    string
		heard  []string
		code   int
		runs   int
	}{
		"it tells": {`echo "$1 $2"; echo one >&3; printf 'two\nhalf a line' >&3`, "--tell 3\n", []string{"one\n", "two\n"}, 0, 1},
		"it does not know how": {`if [ -n "$1" ]; then echo "unexpected argument '$1' found" >&2; exit 2; fi; echo done`,
			"done\n", nil, 0, 2},
		"it fails on the way":        {`echo one >&3; echo half; exit 7`, "half\n", []string{"one\n"}, 7, 1},
		"it fails whatever is asked": {`echo no; exit 7`, "no\n", nil, 7, 2},
		"it says too much": {`i=0; while [ $i -lt 200 ]; do printf '%01000d' $i; i=$((i+1)); done >&3; echo >&3
			i=0; while [ $i -lt 100 ]; do printf '%01000d\n' 0; i=$((i+1)); done >&3; echo end >&3`, "", nil, 0, 1},
	} {
		t.Run(name, func(t *testing.T) {
			r, calls := programs(t)
			var heard []string
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			out, err := r.Run(ctx, loud(c.script, &heard))
			var exit *action.ExitError
			if out != c.out || (err != nil) != (c.code != 0) || errors.As(err, &exit) && exit.Code != c.code {
				t.Errorf("got %q, %v", out, err)
			}
			if strings.HasPrefix(name, "it says") {
				if len(heard) != 101 || heard[100] != "end\n" {
					t.Errorf("%d lines", len(heard))
				}
			} else if !slices.Equal(heard, c.heard) {
				t.Errorf("heard %q", heard)
			}
			got := slices.DeleteFunc(calls(), func(l string) bool { return !strings.HasPrefix(l, "run --quiet") }) // a script has several lines
			if len(got) != c.runs || !strings.Contains(got[0], "--property=OpenFile="+r.Pipes+"/loud.progress:progress") ||
				c.runs == 2 && (strings.Contains(got[1], "OpenFile") || strings.Contains(got[1], "--tell")) {
				t.Errorf("%d runs: %q", len(got), got)
			}
			if left, err := os.ReadDir(r.Pipes); err != nil || len(left) != 0 {
				t.Errorf("left behind: %v, %v", left, err)
			}
		})
	}
}

// Nothing about the pipe is a reason not to run the program.
func TestProgressIsNotImportant(t *testing.T) {
	r, calls := programs(t)
	good := r.Pipes
	r.Pipes = "/nowhere"
	var heard []string
	if out, err := r.Run(t.Context(), loud("echo fine", &heard)); err != nil || out != "fine\n" || strings.Contains(calls()[0], "OpenFile") {
		t.Errorf("got %q, %v, %q", out, err, calls())
	}
	// What a crash left behind is in nobody's way.
	r.Pipes = good
	if err := os.WriteFile(good+"/loud.progress", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(t.Context(), loud("echo one >&3", &heard)); err != nil || !slices.Equal(heard, []string{"one\n"}) {
		t.Errorf("heard %q, %v", heard, err)
	}
	// Whoever is stopped is not started again.
	before := len(calls())
	ctx, cancel := context.WithCancelCause(t.Context())
	why := errors.New("the person does not want it")
	time.AfterFunc(200*time.Millisecond, func() { cancel(why) })
	if _, err := r.Run(ctx, loud("exec /usr/bin/sleep 987", &heard)); !errors.Is(err, why) {
		t.Errorf("got %v", err)
	}
	if got := calls()[before:]; len(got) != 2 || !strings.HasPrefix(got[1], "control stop hale-job-loud-") {
		t.Errorf("got %q", got)
	}
}
