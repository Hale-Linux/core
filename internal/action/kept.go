package action

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Where ostree keeps the versions, and what bootc wrote down about each of them.
const ostreeRepo = "sysroot/ostree/repo"

// offered is what the server had when it was asked last. bootc writes that down with
// the image it downloaded last. After somebody went back or cancelled an update this
// is not the one that runs, and with that one it goes on telling what was new then.
func offered(w *World, running *bootcEntry, others ...*bootcEntry) *image {
	told, name := running.CachedUpdate.image(), running.image().Name
	last := lastDownload(w, name)
	if last == "" || last == running.commit() {
		return told
	}
	for _, e := range others {
		if e.commit() == last {
			return cmp.Or(e.CachedUpdate.image(), e.image())
		}
	}
	return cmp.Or(kept(w, name, last), told)
}

// lastDownload is the commit that ostree made of the image that was downloaded last.
func lastDownload(w *World, name string) string {
	var branch strings.Builder // the name of the image, written as bootc does it
	letter := false
	for _, c := range []byte("docker://" + name) {
		before := letter
		letter = c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
		switch {
		case letter, c == '-', c == '/' && before:
			branch.WriteByte(c)
		case c == '_':
			branch.WriteString("__")
		default:
			fmt.Fprintf(&branch, "_%02X_", c)
		}
	}
	raw, err := os.ReadFile(filepath.Join(w.Root, ostreeRepo, "refs/heads/ostree/container/image", branch.String()))
	if commit := strings.TrimSpace(string(raw)); err == nil && len(commit) == 64 {
		return commit
	}
	return ""
}

// kept reads what the server had from the files of a download that cannot be started
// any more: `bootc status` is silent about those.
func kept(w *World, name, commit string) *image {
	object := filepath.Join(w.Root, ostreeRepo, "objects", commit[:2], commit[2:])
	for _, in := range []struct{ file, digest, about string }{
		{".commitmeta", "ostree-ext.cached.manifest-digest", "ostree-ext.cached.config"}, // came to the server later
		{".commit", "ostree.manifest-digest", "ostree.container.image-config"},           // was downloaded
	} {
		raw, err := os.ReadFile(object + in.file)
		if err != nil {
			continue
		}
		var about struct {
			Created string `json:"created"`
			Config  struct {
				Labels map[string]string `json:"Labels"`
			} `json:"config"`
		}
		found, err := digest(value(raw, in.digest))
		if err != nil || json.Unmarshal([]byte(value(raw, in.about)), &about) != nil {
			continue
		}
		return &image{Name: name, Version: about.Config.Labels["org.opencontainers.image.version"], Time: about.Created, Digest: found}
	}
	return nil
}

// value looks up a text in a file of ostree. Each begins with names and values: a
// name ends with a zero, and its value begins at the next multiple of eight.
func value(raw []byte, name string) string {
	at := bytes.Index(raw, []byte(name+"\x00"))
	if at < 0 {
		return ""
	}
	at += len(name) + 1
	at = min(at+(-at&7), len(raw))
	text, kind, _ := bytes.Cut(raw[at:], []byte{0})
	if !bytes.HasPrefix(kind, []byte("\x00s")) { // it is no text
		return ""
	}
	return string(text)
}
