package mood

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func keeper(t *testing.T) *Keeper {
	t.Helper()
	old := syscall.Umask(0o077) // as haled has it
	t.Cleanup(func() { syscall.Umask(old) })
	dir := t.TempDir()
	k := &Keeper{Dir: filepath.Join(dir, "mood"), Passwd: filepath.Join(dir, "passwd"), Shadow: filepath.Join(dir, "shadow")}
	put(t, k.Passwd, `root:x:0:0::/root:/bin/bash
greeter:x:980:980::/var/lib/greeter:/bin/bash
deniz:x:1000:1000:Deniz Kaya:/var/home/deniz:/usr/bin/fish
ada:x:1001:1001::/var/home/ada:/usr/bin/fish
locked:x:1002:1002::/var/home/locked:/usr/bin/fish
robot:x:1003:1003::/var/home/robot:/usr/sbin/nologin
../ada:x:1004:1004::/var/home/x:/usr/bin/fish
.deniz.new:x:1005:1005::/var/home/y:/usr/bin/fish
noshadow:x:1006:1006::/var/home/z:/usr/bin/fish
nobody:x:65534:65534::/:/bin/bash
`)
	put(t, k.Shadow, `root:$y$a:1::::::
greeter:$y$a:1::::::
deniz:$y$a:1::::::
ada::1::::::
locked:!$y$a:1::::::
robot:$y$a:1::::::
../ada:$y$a:1::::::
.deniz.new:$y$a:1::::::
nobody:$y$a:1::::::
`)
	return k
}

func put(t *testing.T, file, content string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSet(t *testing.T) {
	k := keeper(t)
	file := filepath.Join(k.Dir, "deniz")
	for _, word := range []string{"night", "day", "auto"} {
		if err := k.Set(1000, word); err != nil {
			t.Fatal(err)
		}
		if raw, err := os.ReadFile(file); err != nil || string(raw) != word+"\n" {
			t.Errorf("%q, %v", raw, err)
		}
	}
	dir, _ := os.Stat(k.Dir)
	info, _ := os.Stat(file)
	if dir.Mode().Perm() != 0o755 || info.Mode().Perm() != 0o644 {
		t.Errorf("the login screen cannot read it: %v, %v", dir.Mode(), info.Mode())
	}
	// What is there already is not written again.
	if err := k.Set(1000, "auto"); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.Stat(file); !os.SameFile(info, again) {
		t.Error("written again")
	}
	if err := k.Set(1001, "day"); err != nil { // nobody else is touched
		t.Fatal(err)
	}
	if !says(file, "auto") || !says(filepath.Join(k.Dir, "ada"), "day") {
		t.Error("one person changed the file of another")
	}
}

func TestWhoAndWhat(t *testing.T) {
	k := keeper(t)
	for _, word := range []string{"", "Night", "night\n", "day ", "../x", "auto\x00"} {
		if err := k.Set(1000, word); !errors.Is(err, ErrWord) {
			t.Errorf("%q: %v", word, err)
		}
	}
	for _, uid := range []uint32{0, 980, 1002, 1003, 1004, 1005, 1006, 4242, 65534} {
		if err := k.Set(uid, "day"); !errors.Is(err, ErrNobody) {
			t.Errorf("%d: %v", uid, err)
		}
	}
	if _, err := os.Lstat(k.Dir); !os.IsNotExist(err) {
		t.Error("something was written")
	}
	k.Shadow += "x"
	if err := k.Set(1000, "day"); err == nil {
		t.Error("nobody knows whether the account is locked")
	}
}

// Nothing is written to where a link leads.
func TestLinks(t *testing.T) {
	k := keeper(t)
	other := filepath.Join(t.TempDir(), "other")
	put(t, other, "precious")
	if err := os.Mkdir(k.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"deniz", ".deniz.new"} {
		if err := os.Symlink(other, filepath.Join(k.Dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := k.Set(1000, "day"); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(other); string(raw) != "precious" || !says(filepath.Join(k.Dir, "deniz"), "day") {
		t.Errorf("behind the link: %q", raw)
	}

	k = keeper(t)
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, k.Dir); err != nil {
		t.Fatal(err)
	}
	if err := k.Set(1000, "day"); err == nil {
		t.Error("the folder leads elsewhere")
	}
	if files, _ := os.ReadDir(elsewhere); len(files) != 0 {
		t.Error("written there")
	}
}

func TestGoneAccounts(t *testing.T) {
	k := keeper(t)
	if err := os.Mkdir(k.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(k.Dir, "gone"), "day\n")
	put(t, filepath.Join(k.Dir, "ada"), "day\n")
	if err := k.Set(1000, "day"); err != nil {
		t.Fatal(err)
	}
	files, _ := os.ReadDir(k.Dir)
	if len(files) != 2 || files[0].Name() != "ada" || files[1].Name() != "deniz" {
		t.Errorf("got %v", files)
	}
}
