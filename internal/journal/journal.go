// Package journal keeps what was done to the computer, one JSON object per line.
// Lines are only ever added; the last line about an event is the one that counts.
package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/atomicfile"
	"github.com/Hale-Linux/core/internal/text"
)

// Record is an event together with what is needed to repeat it or take it back.
type Record struct {
	api.Event
	// Request is what was asked for, in the form that was performed.
	Request *api.Request `json:"request,omitempty"`
	// Back is the request that takes the change back.
	Back *api.Request `json:"back,omitempty"`
	// Undoes is the event this one takes back.
	Undoes string `json:"undoes,omitempty"`
}

const (
	files   = 3   // the running file and two older ones
	inMind  = 200 // events kept in memory; older ones are read from the files
	maxLine = 256 << 10
)

// Journal is safe for use by several goroutines.
type Journal struct {
	dir   string
	limit int64

	mu     sync.Mutex
	f      *os.File
	size   int64
	recent []Record // oldest first
}

// Open reads the journal in dir and prepares it for writing. A file grows to
// about limit bytes before a new one begins.
func Open(dir string, limit int64) (*Journal, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	j := &Journal{dir: dir, limit: limit}
	name := j.name(0)
	f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	j.f = f
	if err := j.mend(); err != nil {
		f.Close()
		return nil, err
	}
	for i := files - 1; i >= 0; i-- {
		if err := each(j.name(i), j.remember); err != nil {
			f.Close()
			return nil, err
		}
	}
	return j, nil
}

func (j *Journal) name(i int) string {
	if i == 0 {
		return filepath.Join(j.dir, "journal.jsonl")
	}
	return filepath.Join(j.dir, fmt.Sprintf("journal.%d.jsonl", i))
}

// mend cuts off half a line that a power cut left at the end, so that the next
// one does not become part of it.
func (j *Journal) mend() error {
	info, err := j.f.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	buf := make([]byte, 4096)
	end := size
	for end > 0 {
		n := min(end, int64(len(buf)))
		if _, err := j.f.ReadAt(buf[:n], end-n); err != nil {
			return err
		}
		if i := bytes.LastIndexByte(buf[:n], '\n'); i >= 0 {
			end = end - n + int64(i) + 1
			break
		}
		end -= n
	}
	if end != size {
		if err := j.f.Truncate(end); err != nil {
			return err
		}
	}
	j.size = end
	return nil
}

// each calls fn for every record in a file. Lines that cannot be read are
// skipped: one damaged line must not hide the others.
func each(name string, fn func(Record)) error {
	f, err := os.Open(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 16<<10)
	var line []byte
	long := false
	for {
		part, err := r.ReadSlice('\n')
		if !long {
			line = append(line, part...)
			long = len(line) > maxLine
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		var rec Record
		if !long && len(line) > 0 && json.Unmarshal(line, &rec) == nil && rec.ID != "" {
			fn(rec)
		}
		line, long = line[:0], false
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// remember puts a record into memory, in place of an older one about the same
// event, and lets go of the oldest ones that are settled.
func (j *Journal) remember(rec Record) {
	if i := slices.IndexFunc(j.recent, func(r Record) bool { return r.ID == rec.ID }); i >= 0 {
		j.recent[i] = rec
		return
	}
	j.recent = append(j.recent, rec)
	if len(j.recent) <= inMind {
		return
	}
	if i := slices.IndexFunc(j.recent, func(r Record) bool { return !open(r) }); i >= 0 {
		j.recent = slices.Delete(j.recent, i, i+1)
	}
}

func open(r Record) bool { return r.State == api.StateRunning || r.State == api.StateWaiting }

// Note changes what is known about an event without writing it down, for progress
// that nobody needs after a restart.
func (j *Journal) Note(rec Record) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.remember(rec)
}

// Put writes a record and only returns once it is on the disk.
func (j *Journal) Put(rec Record) error {
	if rec.ID == "" {
		return errors.New("a record needs an id")
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if len(line) >= maxLine {
		return errors.New("the record is too long")
	}
	line = append(line, '\n')
	j.mu.Lock()
	defer j.mu.Unlock()
	// Memory first: what runs right now has to be visible even with a full disk.
	j.remember(rec)
	if j.f == nil {
		return os.ErrClosed
	}
	if j.size > 0 && j.size+int64(len(line)) > j.limit {
		if err := j.rotate(); err != nil {
			return err
		}
	}
	n, err := j.f.Write(line)
	if err != nil {
		if n > 0 { // half a line would spoil the next one
			_ = j.f.Truncate(j.size)
		}
		return err
	}
	j.size += int64(n)
	return j.f.Sync()
}

// rotate starts a new file. What is still open is written into it again, so that
// it cannot be lost when the oldest file goes.
func (j *Journal) rotate() error {
	for i := files - 1; i > 0; i-- {
		if err := os.Rename(j.name(i-1), j.name(i)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	f, err := os.OpenFile(j.name(0), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	j.f.Close()
	j.f, j.size = f, 0
	for _, r := range j.recent {
		if !open(r) {
			continue
		}
		line, err := json.Marshal(r)
		if err != nil {
			return err
		}
		n, err := f.Write(append(line, '\n'))
		if err != nil {
			return err
		}
		j.size += int64(n)
	}
	return atomicfile.SyncDir(j.dir)
}

// Get finds an event by its id.
func (j *Journal) Get(id string) (Record, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, r := range j.recent {
		if r.ID == id {
			return r, true
		}
	}
	for i := range files {
		var found Record
		_ = each(j.name(i), func(r Record) {
			if r.ID == id {
				found = r
			}
		})
		if found.ID != "" {
			return found, true
		}
	}
	return Record{}, false
}

// List returns up to limit events older than before (0: from the newest on),
// newest first, that keep says yes to.
func (j *Journal) List(limit int, before int64, keep func(Record) bool) []Record {
	j.mu.Lock()
	defer j.mu.Unlock()
	pick := func(all []Record) []Record {
		var out []Record
		for _, r := range slices.Backward(all) {
			if (before <= 0 || r.Time < before) && keep(r) {
				if out = append(out, r); len(out) == limit {
					break
				}
			}
		}
		return out
	}
	if limit <= 0 {
		return nil
	}
	out := pick(j.recent)
	if len(out) == limit || len(j.recent) < inMind {
		return out // memory had enough, or it has everything there is
	}
	return pick(j.all())
}

// all reads the whole journal, one record per event, in the order they began.
func (j *Journal) all() []Record {
	var all []Record
	at := map[string]int{}
	for i := files - 1; i >= 0; i-- {
		_ = each(j.name(i), func(r Record) {
			if n, ok := at[r.ID]; ok {
				all[n] = r
				return
			}
			at[r.ID] = len(all)
			all = append(all, r)
		})
	}
	return all
}

// Settle closes what was open when the service stopped in the middle: running
// work has failed, questions are no longer asked. It returns how many there were.
func (j *Journal) Settle() (int, error) {
	j.mu.Lock()
	var left []Record
	for _, r := range j.recent {
		if open(r) {
			left = append(left, r)
		}
	}
	j.mu.Unlock()
	for _, r := range left {
		if r.State == api.StateRunning {
			r.State = api.StateFailed
			r.Detail = text.New("Yarıda kaldı, bilgisayar ya da hizmet yeniden başladı.", "It was cut short when the computer or the service restarted.")
		} else {
			r.State = api.StateRefused
			r.Detail = text.New("Yanıtlanmadan bilgisayar yeniden başladı. Hiçbir şey değişmedi.", "The computer restarted before you answered. Nothing was changed.")
		}
		r.Undo = api.UndoNo
		if err := j.Put(r); err != nil {
			return len(left), err
		}
	}
	return len(left), nil
}

// Close closes the file.
func (j *Journal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f == nil {
		return nil
	}
	err := j.f.Close()
	j.f = nil
	return err
}
