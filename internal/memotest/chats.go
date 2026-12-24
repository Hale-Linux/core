package memotest

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"time"
)

// The chats of the pretend assistant. It answers like the real one, with its
// quirks: null for an empty list, times to the minute, an English name for chats
// without one, and the first picture of a message apart from the others.

// say adds a message to a chat, unless the chat is gone.
func (m *Memo) say(chat, role, content string, pictures []string, events []any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.talks[chat]; ok {
		first, more := "", []string(nil)
		if len(pictures) > 0 {
			first, more = pictures[0], pictures[1:]
		}
		m.talks[chat] = append(m.talks[chat], map[string]any{"role": role, "content": content, "image_path": first, "more_images": more, "sent_at": time.Now().Format(time.RFC3339), "agent_events": events})
	}
}

// Put adds a chat with messages.
func (m *Memo) Put(chat, title string, messages ...map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !slices.Contains(m.order, chat) {
		m.order = append(m.order, chat)
	}
	m.talks[chat], m.Titles[chat] = messages, title
}

// Lose deletes a chat, as somebody in its window would.
func (m *Memo) Lose(chat string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.talks, chat)
	m.order = slices.DeleteFunc(m.order, func(c string) bool { return c == chat })
}

// Heard is Sent, for looking while it works.
func (m *Memo) Heard() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.Sent)
}

// Has tells whether a chat is there.
func (m *Memo) Has(chat string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.talks[chat]
	return ok
}

func (m *Memo) list(w http.ResponseWriter, _ *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []map[string]any
	for _, chat := range slices.Backward(m.order) {
		title := m.Titles[chat]
		if title == "" {
			title = "New Chat"
		}
		all = append(all, map[string]any{"id": chat, "title": title, "updated_at": time.Now().Format("2006-01-02 15:04"), "msg_count": len(m.talks[chat]), "assistant": cmp.Or(m.Who[chat], "memo")})
	}
	_ = json.NewEncoder(w).Encode(all)
}

// Becomes changes the state of another assistant and says that something did.
func (m *Memo) Becomes(id, state string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Others[id] = state; state == "" {
		delete(m.Others, id)
	}
	m.news++
	m.activity = maps.Clone(m.activity)
	m.activity["assistants"] = m.news
	close(m.changed)
	m.changed = make(chan struct{})
}

func (m *Memo) assistants(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Old {
		http.NotFound(w, r)
		return
	}
	names := map[string]string{"claude-code": "Claude", "codex": "Codex"}
	self := "Memo"
	if m.Through != "" {
		self = "Memo (" + names[m.Through] + ")"
	}
	all := []map[string]string{{"id": "memo", "name": self, "state": cmp.Or(m.Others["memo"], "ready")}}
	for _, id := range slices.Sorted(maps.Keys(m.Others)) {
		if id == "memo" {
			continue
		}
		all = append(all, map[string]string{"id": id, "name": cmp.Or(names[id], id), "state": m.Others[id]})
	}
	_ = json.NewEncoder(w).Encode(all)
}

func (m *Memo) messages(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	all, ok := m.talks[r.URL.Query().Get("chat_id")]
	if !ok {
		http.Error(w, "chat not found", http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(all)
}

func (m *Memo) delete(w http.ResponseWriter, r *http.Request) {
	chat := body(r)["id"]
	if !m.Has(chat) {
		http.Error(w, "session not found: "+chat, http.StatusInternalServerError)
		return
	}
	m.Lose(chat)
	_, _ = io.WriteString(w, `{"ok":true}`)
}

func (m *Memo) picture(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, ok := m.Pictures[r.URL.Query().Get("path")]
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"data": "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)})
}

func (m *Memo) upload(r *http.Request) (fields map[string]string, paths []string) {
	if err := r.ParseMultipartForm(90 << 20); err != nil {
		m.t.Error(err)
		return nil, nil
	}
	for _, head := range r.MultipartForm.File["file"] {
		f, err := head.Open()
		if err != nil {
			m.t.Error(err)
			return nil, nil
		}
		raw, err := io.ReadAll(f)
		if err = errors.Join(err, f.Close()); err != nil {
			m.t.Error(err)
		}
		path := "/sealed/" + head.Filename
		m.mu.Lock()
		m.Pictures[path] = raw
		m.mu.Unlock()
		paths = append(paths, path)
	}
	return map[string]string{"chat_id": r.FormValue("chat_id"), "message": r.FormValue("message")}, paths
}
