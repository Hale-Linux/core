package atomicfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteAndRemove(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "a.json")
	// What a power cut left behind, once as a file and once as a trap.
	if err := os.WriteFile(next(name), []byte("half"), 0o666); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"one", "two, longer", ""} {
		if err := Write(name, []byte(content), 0o640); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(name)
		info, statErr := os.Stat(name)
		if err != nil || statErr != nil || string(raw) != content || info.Mode().Perm() != 0o640 {
			t.Errorf("got %q with %v, %v, %v", raw, info.Mode(), err, statErr)
		}
	}
	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("safe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, next(name)); err != nil {
		t.Fatal(err)
	}
	if err := Write(name, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(victim); err != nil || string(raw) != "safe" {
		t.Errorf("a link was followed: %q, %v", raw, err)
	}
	if err := os.WriteFile(next(name), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 1 {
		t.Errorf("left behind: %v, %v", left, err)
	}
	if err := Write(filepath.Join(dir, "missing", "b"), nil, 0o600); err == nil {
		t.Error("wrote into a folder that is not there")
	}
}
