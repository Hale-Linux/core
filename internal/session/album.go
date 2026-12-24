package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Hale-Linux/core/internal/memo"
)

const (
	// maxPictures is what the assistant takes with one question. The contract would
	// allow four, but it has no way to receive more than one yet.
	maxPictures = 1
	maxPicture  = 20 << 20
	// The pictures of old messages are copies in memory: the assistant keeps the
	// originals encrypted, and nothing readable may get to the disk.
	albumSize = 48 << 20
)

var pictureKinds = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp"}

// attached are the pictures of a question, open until they are sent.
type attached []memo.File

func (a attached) close() {
	for _, f := range a {
		_ = f.Content.(*os.File).Close()
	}
}

// attach opens and checks pictures.
func attach(paths []string) (all attached, err error) {
	if len(paths) > maxPictures {
		return nil, fmt.Errorf("%w: the assistant takes %d picture at a time", ErrInvalid, maxPictures)
	}
	defer func() {
		if err != nil {
			all.close()
			all = nil
		}
	}()
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			return all, fmt.Errorf("%w: a picture needs its whole path", ErrInvalid)
		}
		// Whatever it is, opening must not wait.
		f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
		if err != nil {
			return all, fmt.Errorf("%w: a picture cannot be read: %w", ErrInvalid, err)
		}
		all = append(all, memo.File{Content: f})
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxPicture {
			return all, fmt.Errorf("%w: a picture is a file of at most 20 MB", ErrInvalid)
		}
		begin := make([]byte, 512)
		n, _ := f.ReadAt(begin, 0)
		kind, ok := pictureKinds[http.DetectContentType(begin[:n])]
		if !ok {
			return all, fmt.Errorf("%w: a picture is PNG, JPEG or WebP", ErrInvalid)
		}
		// The assistant goes by the name, and it may be wrong.
		one := &all[len(all)-1]
		one.Name, one.Size = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))+kind, info.Size()
	}
	return all, nil
}

// album has readable copies of the pictures in chats, in a folder that is only in
// memory and ends with the session.
type album struct {
	dir string
	log *slog.Logger
	mu  sync.Mutex
}

// fetch returns the copies for the pictures of these messages. When there are too
// many, the oldest are left out.
func (a *album) fetch(ctx context.Context, c *memo.Client, said []memo.Said) map[string]string {
	a.mu.Lock()
	defer a.mu.Unlock()
	copies, used := map[string]string{}, int64(0)
	for _, s := range slices.Backward(said) {
		if s.Picture == "" || copies[s.Picture] != "" {
			continue
		}
		sum := sha256.Sum256([]byte(s.Picture))
		file := filepath.Join(a.dir, hex.EncodeToString(sum[:16]))
		info, err := os.Stat(file)
		if err != nil {
			info, err = a.copy(ctx, c, s.Picture, file, min(maxPicture, albumSize-used))
		}
		if errors.Is(err, memo.ErrTooLarge) && used > 0 {
			break // full
		}
		if err != nil {
			a.log.Warn("a picture of a chat cannot be shown", "error", err)
			if ctx.Err() != nil {
				break
			}
			continue
		}
		now := time.Now()
		_ = os.Chtimes(file, now, now)
		copies[s.Picture], used = file, used+info.Size()
	}
	a.tidy(copies)
	return copies
}

func (a *album) copy(ctx context.Context, c *memo.Client, path, file string, most int64) (info os.FileInfo, err error) {
	if err := os.MkdirAll(a.dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(a.dir, "new-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err = errors.Join(err, f.Close()); err != nil {
			_ = os.Remove(f.Name())
		}
	}()
	if err := c.Picture(ctx, path, f, most); err != nil {
		return nil, err
	}
	begin := make([]byte, 512)
	n, err := f.ReadAt(begin, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if !strings.HasPrefix(http.DetectContentType(begin[:n]), "image/") {
		return nil, errors.New("it is not a picture")
	}
	if info, err = f.Stat(); err != nil {
		return nil, err
	}
	return info, os.Rename(f.Name(), file)
}

// tidy removes the copies that were not needed for the longest time, except those
// that are shown, until the rest fits.
func (a *album) tidy(keep map[string]string) {
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		return
	}
	var files []os.FileInfo
	total := int64(0)
	for _, e := range entries {
		if info, err := e.Info(); err == nil {
			files, total = append(files, info), total+info.Size()
		}
	}
	needed := map[string]bool{}
	for _, file := range keep {
		needed[filepath.Base(file)] = true
	}
	slices.SortFunc(files, func(a, b os.FileInfo) int { return a.ModTime().Compare(b.ModTime()) })
	for _, f := range files {
		if total <= albumSize {
			return
		}
		if !needed[f.Name()] && os.Remove(filepath.Join(a.dir, f.Name())) == nil {
			total -= f.Size()
		}
	}
}

// clear removes all copies. Those of other chats are fetched again when needed.
func (a *album) clear() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := os.RemoveAll(a.dir); err != nil {
		a.log.Warn("copies of pictures stay until the end of the session", "error", err)
	}
}
