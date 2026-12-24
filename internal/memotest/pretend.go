package memotest

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Memo pretends to be the assistant, as far as the desktop talks to it.
type Memo struct {
	t       *testing.T
	address string // the file

	mu       sync.Mutex
	server   *httptest.Server
	activity map[string]any
	changed  chan struct{}
	chats    int
	answers  map[string]chan bool        // open questions
	talks    map[string][]map[string]any // messages by chat
	order    []string
	working  map[string]chan struct{} // chats at work; closed when they shall stop

	// Play answers a request. It gets the message and the chat, and writes with
	// the functions of Turn. Returning ends the answer.
	Play func(turn *Turn)
	// Sent are the requests that came in, as "chat: message".
	Sent []string
	// Refuse makes it forget the chat of the next request.
	Refuse bool
	// Titles are the names of chats, Pictures what /api/image shows, by its path.
	Titles   map[string]string
	Pictures map[string][]byte
	// Old makes it one from before there were keys. Otherwise it writes a new one
	// whenever it wakes, before its address, and answers nobody without it.
	Old bool
	// Others are the assistants besides itself, "id" to state; Who answers in which chat.
	Others map[string]string
	Who    map[string]string
	// Through is the other assistant that it thinks with itself.
	Through string
	news    int
	// Slip is an assistant that says it is ready and then is not.
	Slip string
}

// NewMemo returns an assistant that sleeps. address is the file where it says
// where it is once it is awake.
func NewMemo(t *testing.T, address string) *Memo {
	return &Memo{t: t, address: address, activity: map[string]any{"state": "idle"}, changed: make(chan struct{}), answers: map[string]chan bool{}, working: map[string]chan struct{}{},
		talks: map[string][]map[string]any{}, Titles: map[string]string{}, Pictures: map[string][]byte{}, Others: map[string]string{}, Who: map[string]string{}}
}

// Wake starts it.
func (m *Memo) Wake() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/mascot/activity", m.follow)
	mux.HandleFunc("GET /api/assistants", m.assistants)
	mux.HandleFunc("POST /api/chats/new", m.newChat)
	mux.HandleFunc("GET /api/chats", m.list)
	mux.HandleFunc("GET /api/messages", m.messages)
	mux.HandleFunc("GET /api/image", m.picture)
	mux.HandleFunc("POST /api/chats/delete", m.delete)
	mux.HandleFunc("POST /api/send/stream", m.send)
	mux.HandleFunc("POST /api/send_file/stream", m.send)
	mux.HandleFunc("POST /api/agent/permission", m.permit)
	mux.HandleFunc("POST /api/chats/stop", func(_ http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		chat := body(r)["chat_id"]
		if stop, ok := m.working[chat]; ok {
			close(stop)
			delete(m.working, chat)
		}
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.server != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(m.address), 0o700); err != nil {
		m.t.Error(err)
	}
	var handler http.Handler = mux
	if !m.Old {
		key := m.newKey()
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+key {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			mux.ServeHTTP(w, r)
		})
	}
	m.server = httptest.NewServer(handler)
	if err := os.WriteFile(m.address, []byte(m.server.URL+"\n"), 0o600); err != nil {
		m.t.Error(err)
	}
}

func (m *Memo) newKey() string {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	key := hex.EncodeToString(raw)
	if err := os.WriteFile(filepath.Join(filepath.Dir(m.address), "token"), []byte(key+"\n"), 0o600); err != nil {
		m.t.Error(err)
	}
	return key
}

// Sleep stops it. polite takes the address away first, as a real end does.
func (m *Memo) Sleep(polite bool) {
	m.mu.Lock()
	s := m.server
	m.server = nil
	if polite {
		_ = os.Remove(m.address)
	}
	m.mu.Unlock()
	if s != nil {
		s.CloseClientConnections()
		s.Close()
	}
}

// Fall ends it in the middle of everything.
func (m *Memo) Fall() {
	m.mu.Lock()
	s := m.server
	m.server = nil
	_ = os.Remove(m.address)
	m.mu.Unlock()
	s.CloseClientConnections()
}

// Does sets what it does at the moment.
func (m *Memo) Does(state, tool, action string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.activity = map[string]any{"state": state, "tool_name": tool, "action": action, "assistants": m.news}
	close(m.changed)
	m.changed = make(chan struct{})
}

func (m *Memo) follow(w http.ResponseWriter, r *http.Request) {
	for {
		m.mu.Lock()
		now, changed := m.activity, m.changed
		m.mu.Unlock()
		if !event(w, now) {
			return
		}
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		}
	}
}

func event(w http.ResponseWriter, v any) bool {
	raw, _ := json.Marshal(v)
	_, err := fmt.Fprintf(w, "data: %s\n\n", raw)
	w.(http.Flusher).Flush()
	return err == nil
}

func body(r *http.Request) map[string]string {
	raw, _ := io.ReadAll(r.Body)
	all := map[string]any{}
	_ = json.Unmarshal(raw, &all)
	texts := map[string]string{}
	for k, v := range all {
		texts[k] = fmt.Sprint(v)
	}
	return texts
}

func (m *Memo) newChat(w http.ResponseWriter, r *http.Request) {
	b := body(r)
	if b["activate"] != "false" {
		m.t.Errorf("a new chat pushes the window aside: %v", b)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	who := b["assistant"]
	if state, known := m.Others[who]; who != "" && (state != "ready" || who == m.Slip) {
		code, status := "assistant_unknown", http.StatusBadRequest
		if known {
			code, status = "assistant_not_ready", http.StatusConflict
		}
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"error":"Claude bu bilgisayarda kullanılamıyor.","error_code":%q}`, code)
		return
	}
	if who == "" {
		who = m.Through
	}
	m.chats++
	chat := fmt.Sprintf("chat%d", m.chats)
	if who != "" {
		m.Who[chat] = who
	}
	m.talks[chat], m.order = nil, append(m.order, chat)
	fmt.Fprintf(w, `{"id":%q}`, chat)
}

func (m *Memo) send(w http.ResponseWriter, r *http.Request) {
	var b map[string]string
	var pictures []string
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		b, pictures = m.upload(r)
	} else {
		b = body(r)
	}
	chat := b["chat_id"]
	m.mu.Lock()
	refuse, play := m.Refuse, m.Play
	m.Refuse = false
	_, known := m.talks[chat]
	away := m.Others["memo"] == "sign-in" && m.Who[chat] == "" || m.Who[chat] != "" && m.Others[m.Who[chat]] != "ready"
	m.Sent = append(m.Sent, chat+": "+b["message"])
	m.mu.Unlock()
	switch {
	case refuse:
		http.Error(w, "no such chat", http.StatusNotFound)
		return
	case !known: // it only finds out when the stream is open
		event(w, map[string]any{"error": "sohbet bulunamadı: " + chat, "done": true})
		return
	}
	if away {
		said := "no"
		if m.Others["memo"] == "sign-in" {
			said = "Bir hesapla giriş yapman gerekiyor."
		}
		event(w, map[string]any{"error": said, "error_code": "assistant_not_ready", "done": true})
		return
	}
	// As in the real one, the work goes on when nobody listens any more.
	turn := &Turn{memo: m, w: w, stop: make(chan struct{}), Message: b["message"]}
	m.mu.Lock()
	m.working[chat] = turn.stop
	m.mu.Unlock()
	m.say(chat, "user", b["message"], pictures, nil)
	play(turn)
	if !turn.ended {
		// It writes the answer down before it says that this was all.
		m.say(chat, "assistant", turn.said, nil, turn.events)
		turn.End("")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.working[chat] == turn.stop {
		delete(m.working, chat)
	}
}

func (m *Memo) permit(w http.ResponseWriter, r *http.Request) {
	b := body(r)
	m.mu.Lock()
	c, ok := m.answers[b["request_id"]]
	delete(m.answers, b["request_id"])
	m.mu.Unlock()
	if !ok {
		http.Error(w, "nobody asked", http.StatusNotFound)
		return
	}
	c <- b["policy"] == "allow_once"
}

// Turn is one answer on its way.
type Turn struct {
	Message string
	memo    *Memo
	w       http.ResponseWriter
	stop    chan struct{}
	ended   bool
	said    string
	events  []any
}

// Gone tells whether it was told to stop.
func (t *Turn) Gone() <-chan struct{} { return t.stop }

// Event sends an event of the agent.
func (t *Turn) Event(e map[string]any) {
	raw, _ := json.Marshal(e)
	t.events = append(t.events, e)
	event(t.w, map[string]any{"content": string(raw), "finish_reason": "agent_event"})
}

// Say writes pieces of text while the model is writing.
func (t *Turn) Say(pieces ...string) {
	for _, p := range pieces {
		t.Event(map[string]any{"type": "narration_delta", "content": p})
	}
}

// Think writes a thought.
func (t *Turn) Think(s string) { event(t.w, map[string]any{"thinking": s}) }

// Step sends an event about a step. args is JSON.
func (t *Turn) Step(kind, id, state, tool, args string) {
	t.Event(map[string]any{"type": kind, "tool": tool, "args": json.RawMessage(args), "step": map[string]any{"id": id, "state": state}})
}

// Found says what a step brought to light; what was said so far was on the way.
func (t *Turn) Found(id, state, sentence string) {
	t.Event(map[string]any{"type": "narration", "content": sentence, "step": map[string]any{"id": id, "state": state, "found": sentence}})
}

// Ask asks the person and returns the answer, or false when it is stopped.
func (t *Turn) Ask(request, step, tool, args string) bool {
	c := make(chan bool, 1)
	t.memo.mu.Lock()
	t.memo.answers[request] = c
	t.memo.mu.Unlock()
	t.Event(map[string]any{"type": "permission_request", "request_id": request, "tool": tool, "args": json.RawMessage(args), "step": map[string]any{"id": step, "state": "waiting"}})
	select {
	case yes := <-c:
		return yes
	case <-t.Gone():
	case <-time.After(20 * time.Second):
		t.memo.t.Error("nobody answered the question")
	}
	return false
}

// Final sends the answer in one piece, twice, the way the agent does at the end.
func (t *Turn) Final(s string) {
	t.said = s
	t.Event(map[string]any{"type": "final_response", "content": s})
	event(t.w, map[string]any{"content": s})
}

// End ends the answer, with an error if there is one.
func (t *Turn) End(problem string) {
	t.ended = true
	event(t.w, map[string]any{"done": true, "error": problem, "finish_reason": "stop"})
}
