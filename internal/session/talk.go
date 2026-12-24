package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/atomicfile"
	"github.com/Hale-Linux/core/internal/memo"
	"github.com/Hale-Linux/core/internal/text"
)

// talk is the chat of the last request. It outlives the service, so that one can
// go on with it the next day.
type talk struct {
	Chat      string `json:"chat"`
	Title     string `json:"title"`
	Assistant string `json:"assistant"`
	Ended     int64  `json:"ended"`          // ms; 0 when nobody knows
	Kept      bool   `json:"kept,omitempty"` // the next question goes on here, however late it comes
}

// chatID is how the assistant names its chats. They go into addresses and into the
// arguments of its window.
var chatID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

func (l *Live) talkFile() string { return filepath.Join(l.State, "talk.json") }

func (l *Live) readTalk() {
	raw, err := os.ReadFile(l.talkFile())
	var t talk
	if err != nil || json.Unmarshal(raw, &t) != nil || !chatID.MatchString(t.Chat) {
		return
	}
	t.Title = text.Clean(t.Title, titleLength)
	if !assistantID.MatchString(t.Assistant) { // from before there were others
		t.Assistant = memo.Own
	}
	l.last = t
}

// talked edits which chat was the last one, and remembers it.
func (l *Live) talked(edit func(*talk)) {
	l.mu.Lock()
	old := l.last
	edit(&l.last)
	same := l.last == old
	l.mu.Unlock()
	if !same {
		poke(l.view)
		l.keepTalk()
	}
}

// keepTalk writes down which chat was the last one.
func (l *Live) keepTalk() {
	l.disk.Lock()
	defer l.disk.Unlock()
	l.mu.Lock()
	raw, err := json.Marshal(l.last)
	l.mu.Unlock()
	if err == nil {
		err = os.MkdirAll(l.State, 0o700)
	}
	if err == nil {
		err = atomicfile.Write(l.talkFile(), raw, 0o600)
	}
	if err != nil {
		l.Log.Warn("the last chat is only remembered until the end of this session", "error", err)
	}
}

// goesOn is the chat that the next question of the field belongs to, or empty when
// it begins a new one. The caller holds the lock.
func (l *Live) goesOn() string {
	if l.req.running() {
		return l.req.chat
	}
	if !l.circle.same(l.last.Assistant, l.circle.Main) && !l.last.Kept {
		return "" // a chat never changes who answers
	}
	// By the clock on the wall: a laptop that was closed in between was not used.
	since := l.Now().Round(0).Sub(time.UnixMilli(l.last.Ended))
	if l.last.Kept || l.last.Ended != 0 && since >= 0 && since < l.Pace.SameTopic {
		return l.last.Chat
	}
	return ""
}

// untilNew lets the desktop know when the next question begins a new chat.
func (l *Live) untilNew() {
	l.mu.Lock()
	rest := time.UnixMilli(l.last.Ended).Add(l.Pace.SameTopic).Sub(l.Now().Round(0))
	l.mu.Unlock()
	if rest > 0 && rest <= l.Pace.SameTopic {
		l.later(rest+10*time.Millisecond, func() { poke(l.view) })
	}
}

// onward is the word that goes on with the last chat: devam or continue, with or
// without a sign after it. The other two i are what a Turkish keyboard writes.
var onward = regexp.MustCompile(`^(?i:devam|cont[iİı]nue)(?:\s*[,:.…!]+\s*|\s+|$)`)

// goOn looks for the word at the beginning of a question and returns what follows
// it. "devam et" alone is itself a request to the assistant.
func goOn(ask string) (rest string, found bool) {
	word := onward.FindString(ask)
	if word == "" {
		return ask, false
	}
	rest = strings.TrimSpace(ask[len(word):])
	if strings.EqualFold(strings.TrimRight(rest, ".!… "), "et") {
		return ask, true
	}
	return rest, true
}

// followTalks tells the desktop to read the chats again, and learns how the last
// one is called now. It does not start the assistant for that.
func (l *Live) followTalks() {
	l.announce(l.talks, l.Pace.Settled, func() {
		if c := l.link.now(); c != nil {
			if all, err := c.Chats(l.ctx); err == nil {
				l.learn(all)
			} else if l.ctx.Err() == nil {
				l.Log.Warn("the chats cannot be read", "error", err)
			}
		}
		l.Out.ChatsChanged()
	})
}

// learn takes over what the list of chats says about the last one.
func (l *Live) learn(all []memo.Chat) {
	l.talked(func(t *talk) {
		if t.Chat == "" || l.req.running() {
			return // it is not in the list before its first message is
		}
		i := slices.IndexFunc(all, func(c memo.Chat) bool { return c.ID == t.Chat })
		switch {
		case i < 0: // somebody has deleted it
			*t = talk{}
		default:
			t.Assistant = all[i].Assistant
			if all[i].Title != "" {
				t.Title = text.Clean(all[i].Title, titleLength)
			}
		}
	})
}
