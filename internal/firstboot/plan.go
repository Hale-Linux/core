// Package firstboot finishes an installation when the computer starts for the
// first time: it creates the person's account and applies what was chosen in the
// installer. Every step can be repeated, so a power cut at any moment only means
// that the next start goes on from there.
package firstboot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Hale-Linux/core/internal/text"
)

// File is what the installer leaves behind, below the root of the file system.
const File = "etc/hale/firstboot.json"

const (
	maxPlan = 1 << 20
	maxHash = 512
)

// Plan is what was chosen in the installer.
type Plan struct {
	Version  int      `json:"version"`
	Language string   `json:"language"`
	Locale   string   `json:"locale"`
	Timezone string   `json:"timezone"`
	Keyboard Keyboard `json:"keyboard"`
	User     User     `json:"user"`
	Look     string   `json:"look,omitempty"` // auto, night, day
	Hostname string   `json:"hostname"`
	Apps     []string `json:"apps"`
	// Memo is handed to the setup of the assistant as it is.
	Memo json.RawMessage `json:"memo,omitempty"`
}

// Keyboard is a layout as the keyboard library calls it.
type Keyboard struct {
	Layout  string `json:"layout"`
	Variant string `json:"variant"`
}

// User is the person. The hash is gone from the file as soon as the account has it.
type User struct {
	Name         string `json:"name"`
	FullName     string `json:"full_name"`
	PasswordHash string `json:"password_hash,omitempty"`
	Autologin    bool   `json:"autologin"`
	Picture      string `json:"picture,omitempty"` // one of those that come with Hale
}

func read(root string) (*Plan, error) {
	f, err := os.Open(filepath.Join(root, File))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxPlan))
	if err != nil {
		return nil, err
	}
	p := &Plan{}
	if err := json.Unmarshal(raw, p); err != nil {
		// The error of the decoder can quote what it read, and there are secrets.
		return nil, errors.New("the file of the installer is damaged")
	}
	return p, nil
}

// secrets lists what must never be written to the log, the longest first: one can be
// a part of another.
func (p *Plan) secrets() []string {
	var memo struct {
		Key    any `json:"api_key"`
		SignIn any `json:"state"`
	}
	_ = json.Unmarshal(p.Memo, &memo)
	key, _ := memo.Key.(string)
	list := []string{p.User.PasswordHash, key}
	// Only Memo knows which part of a sign-in is what. Short words are names.
	var look func(any)
	look = func(part any) {
		switch part := part.(type) {
		case string:
			if len(part) >= 8 {
				list = append(list, part)
			}
		case []any:
			for _, v := range part {
				look(v)
			}
		case map[string]any:
			for _, v := range part {
				look(v)
			}
		}
	}
	look(memo.SignIn)
	slices.SortFunc(list, func(a, b string) int { return len(b) - len(a) })
	return slices.DeleteFunc(list, func(s string) bool { return s == "" })
}

// check looks at the one part without which nobody could use the computer.
func (u User) check() error {
	if n := len(u.Name); n == 0 || n > 31 || u.Name[0] < 'a' || u.Name[0] > 'z' || !only(u.Name, "abcdefghijklmnopqrstuvwxyz0123456789_-") {
		return errors.New("the name of the account cannot be used")
	}
	// It becomes one line for a program: name, colon, hash.
	if h := u.PasswordHash; h != "" && (len(h) > maxHash || !strings.HasPrefix(h, "$") || strings.Count(h, "$") < 3 || !only(h, alphanumeric+"./$=,-_+")) {
		return errors.New("the password of the account cannot be used")
	}
	return nil
}

const alphanumeric = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

func only(s, allowed string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return !strings.ContainsRune(allowed, r) }) < 0
}

// mend replaces what cannot be used. A computer in the wrong time zone is better
// than one that nobody can log in to. It returns what it had to replace.
func (p *Plan) mend(root string) []string {
	var bad []string
	replace := func(field string, ok bool, use func()) {
		if !ok {
			bad = append(bad, field)
			use()
		}
	}
	replace("version", p.Version == 1, func() {})
	replace("language", p.Language == "tr" || p.Language == "en", func() { p.Language = "en" })
	replace("locale", locale(root, p.Locale), func() { p.Locale = localeOf(p.Language) })
	replace("timezone", zone(root, p.Timezone), func() { p.Timezone = "" })
	if p.Look == "" { // from an installer that did not ask; it was dark
		p.Look = night
	}
	replace("look", p.Look == night || p.Look == day || p.Look == auto, func() { p.Look = night })
	pic := &p.User.Picture
	replace("user.picture", len(*pic) <= 64 && only(*pic, "abcdefghijklmnopqrstuvwxyz0123456789_-"), func() { *pic = "" })
	replace("hostname", hostname(p.Hostname), func() { p.Hostname = "hale" })
	k := &p.Keyboard
	replace("keyboard.layout", layout(root, k.Layout), func() {
		*k = Keyboard{Layout: map[string]string{"tr": "tr", "en": "us"}[p.Language]}
	})
	replace("keyboard.variant", variant(root, *k), func() { k.Variant = "" })
	// Commas and colons separate the fields of the account.
	p.User.FullName = text.Clean(strings.NewReplacer(":", " ", ",", " ").Replace(p.User.FullName), 100)
	p.Apps = slices.DeleteFunc(p.Apps, func(app string) bool {
		ok := len(app) <= 255 && strings.Count(app, ".") >= 2 && only(app, alphanumeric+"._-")
		replace("apps", ok, func() {})
		return !ok
	})
	return bad
}

func localeOf(language string) string {
	if language == "tr" {
		return "tr_TR.UTF-8"
	}
	return "en_US.UTF-8"
}

// locale accepts names such as tr_TR.UTF-8 that exist on this computer.
func locale(root, name string) bool {
	short, ok := strings.CutSuffix(name, ".UTF-8")
	if !ok || len(short) > 16 || !only(short, alphanumeric+"_") || !strings.Contains(short, "_") {
		return false
	}
	return isDir(filepath.Join(root, "usr/lib/locale", short+".utf8"))
}

func zone(root, name string) bool {
	if name == "" || len(name) > 64 || !only(name, alphanumeric+"_+-/") || path.Clean("/"+name) != "/"+name {
		return false
	}
	return isFile(filepath.Join(root, "usr/share/zoneinfo", name))
}

func hostname(name string) bool {
	return name != "" && len(name) <= 63 && only(name, "abcdefghijklmnopqrstuvwxyz0123456789-") &&
		!strings.HasPrefix(name, "-") && !strings.HasSuffix(name, "-") && name != "localhost"
}

func layout(root, name string) bool {
	if name == "" || len(name) > 32 || !only(name, alphanumeric+"_-") {
		return false
	}
	_, err := symbols(root, name)
	return err == nil
}

func variant(root string, k Keyboard) bool {
	if k.Variant == "" {
		return true
	}
	if len(k.Variant) > 48 || !only(k.Variant, alphanumeric+"_-") {
		return false
	}
	keys, err := symbols(root, k.Layout)
	return err == nil && bytes.Contains(keys, fmt.Appendf(nil, "xkb_symbols %q", k.Variant))
}

// symbols reads what the system knows of a keyboard. The second folder is only a link that Fedora keeps for old programs. On the day it goes,
// nobody may get another keyboard than the one with which the password was chosen.
func symbols(root, layout string) (keys []byte, err error) {
	for _, dir := range []string{"usr/share/xkeyboard-config-2", "usr/share/X11/xkb"} {
		if keys, err = os.ReadFile(filepath.Join(root, dir, "symbols", layout)); err == nil {
			return keys, nil
		}
	}
	return nil, err
}

func isDir(name string) bool {
	info, err := os.Stat(name)
	return err == nil && info.IsDir()
}

func isFile(name string) bool {
	info, err := os.Stat(name)
	return err == nil && info.Mode().IsRegular()
}
