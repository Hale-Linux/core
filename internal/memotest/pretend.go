package memotest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	activity map[string]string
	changed  chan struct{}
	chats    int
	answers  map[string]chan bool // open questions

	// Play answers a request. It gets the message and the chat, and writes with
	// the functions of Turn. Returning ends the answer.
	Play func(turn *Turn)
	// Shown are the chats the window was told to show.
	Shown []string
	// Sent are the requests that came in, as "chat: message".
	Sent []string
	// Refuse makes it forget its chats.
	Refuse bool
}

// NewMemo returns an assistant that sleeps. address is the file where it says
// where it is once it is awake.
func NewMemo(t *testing.T, address string) *Memo {
	return &Memo{t: t, address: address, activity: map[string]string{"state": "idle"}, changed: make(chan struct{}), answers: map[string]chan bool{}}
}

// Wake starts it.
func (m *Memo) Wake() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/mascot/activity", m.follow)
	mux.HandleFunc("POST /api/chats/new", m.newChat)
	mux.HandleFunc("POST /api/send/stream", m.send)
	mux.HandleFunc("POST /api/agent/permission", m.permit)
	mux.HandleFunc("POST /api/chats/switch", func(_ http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.Shown = append(m.Shown, body(r)["id"])
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.server != nil {
		return
	}
	m.server = httptest.NewServer(mux)
	if err := os.MkdirAll(filepath.Dir(m.address), 0o700); err != nil {
		m.t.Error(err)
	}
	if err := os.WriteFile(m.address, []byte(m.server.URL+"\n"), 0o600); err != nil {
		m.t.Error(err)
	}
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

// Does sets what it does at the moment.
func (m *Memo) Does(state, tool, action string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.activity = map[string]string{"state": state, "tool_name": tool, "action": action}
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
	if b := body(r); b["activate"] != "false" {
		m.t.Errorf("a new chat pushes the window aside: %v", b)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.chats++
	fmt.Fprintf(w, `{"id":"chat%d"}`, m.chats)
}

func (m *Memo) send(w http.ResponseWriter, r *http.Request) {
	b := body(r)
	m.mu.Lock()
	refuse, play := m.Refuse, m.Play
	m.Refuse = false
	m.Sent = append(m.Sent, b["chat_id"]+": "+b["message"])
	m.mu.Unlock()
	if refuse {
		http.Error(w, "no such chat", http.StatusNotFound)
		return
	}
	turn := &Turn{memo: m, w: w, r: r, Message: b["message"]}
	play(turn)
	if !turn.ended {
		turn.End("")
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
	r       *http.Request
	ended   bool
}

// Gone tells whether the person has stopped it.
func (t *Turn) Gone() <-chan struct{} { return t.r.Context().Done() }

// Event sends an event of the agent.
func (t *Turn) Event(e map[string]any) {
	raw, _ := json.Marshal(e)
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

// Step sends an event about a step.
func (t *Turn) Step(kind, id, state, tool, args string) {
	t.Event(map[string]any{"type": kind, "tool": tool, "args": args, "step": map[string]any{"id": id, "state": state}})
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
	t.Event(map[string]any{"type": "permission_request", "request_id": request, "tool": tool, "args": args, "step": map[string]any{"id": step, "state": "waiting"}})
	select {
	case yes := <-c:
		return yes
	case <-t.Gone():
	case <-time.After(20 * time.Second):
		t.memo.t.Error("nobody answered the question")
	}
	return false
}

// Final sends the answer in one piece, the way the agent does at the end.
func (t *Turn) Final(s string) {
	event(t.w, map[string]any{"content": s})
	t.Event(map[string]any{"type": "final_response", "content": s})
}

// End ends the answer, with an error if there is one.
func (t *Turn) End(problem string) {
	t.ended = true
	event(t.w, map[string]any{"done": true, "error": problem, "finish_reason": "stop"})
}
