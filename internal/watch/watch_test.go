package watch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFile(t *testing.T) {
	top := t.TempDir()
	path := filepath.Join(top, "memo", "deep", "address")
	calls := make(chan struct{}, 100)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- File(ctx, path, func() { calls <- struct{}{} }) }()

	hears := func(what string) {
		t.Helper()
		select {
		case <-calls:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: nothing was heard", what)
		}
		for { // several calls for one change are fine
			select {
			case <-calls:
			case <-time.After(30 * time.Millisecond):
				return
			}
		}
	}
	quiet := func(what string) {
		t.Helper()
		select {
		case <-calls:
			t.Errorf("%s: something was heard", what)
		case <-time.After(60 * time.Millisecond):
		}
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	hears("the beginning")
	check(os.WriteFile(filepath.Join(top, "other"), nil, 0o600))
	quiet("another file")
	check(os.MkdirAll(filepath.Dir(path), 0o700))
	hears("the folders")
	check(os.WriteFile(path, []byte("1"), 0o600))
	hears("the file")
	check(os.WriteFile(filepath.Join(filepath.Dir(path), "other"), nil, 0o600))
	quiet("a file beside it")
	_, err := os.ReadFile(path)
	check(err)
	quiet("reading it")
	check(os.WriteFile(path+".new", []byte("2"), 0o600))
	check(os.Rename(path+".new", path))
	hears("a replacement")
	check(os.Remove(path))
	hears("the end of the file")
	check(os.RemoveAll(filepath.Join(top, "memo")))
	hears("the end of its folders")
	check(os.MkdirAll(filepath.Dir(path), 0o700))
	check(os.WriteFile(path, []byte("3"), 0o600))
	hears("all of it again")
	check(os.WriteFile(path, []byte("4"), 0o600))
	hears("one more change")

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("it ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("it goes on after the end")
	}
}
