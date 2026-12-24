package memotest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Question is what a model is asked.
type Question struct {
	Asked   string   // the last message of the person
	Tools   []string // it may use
	Results []string // of the tools it has used since then
}

// Reply is what a model says: text, a tool to use, or both.
type Reply struct {
	Text       string
	Tool, Args string
	Pause      time.Duration // between two words
	Status     int           // of an error
}

// Model starts a server with the interface of OpenAI and returns its address.
func Model(t *testing.T, think func(Question) Reply) string {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"pretend-1","object":"model","context_length":64000}]}`)
	})
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Stream   bool
			Messages []struct {
				Role    string
				Content any
			}
			Tools []struct{ Function struct{ Name string } }
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		q := Question{}
		for _, m := range in.Messages {
			switch text := fmt.Sprint(m.Content); m.Role {
			case "user":
				q.Asked, q.Results = text, nil
			case "tool":
				q.Results = append(q.Results, text)
			}
		}
		for _, tool := range in.Tools {
			q.Tools = append(q.Tools, tool.Function.Name)
		}
		answer(w, r, in.Stream, think(q), len(in.Messages))
	})
	s := httptest.NewServer(mux)
	t.Cleanup(func() { s.CloseClientConnections(); s.Close() })
	return s.URL
}

type object = map[string]any

func answer(w http.ResponseWriter, r *http.Request, stream bool, a Reply, turn int) {
	if a.Status != 0 {
		http.Error(w, `{"error":{"message":"the pretend model does not feel like it"}}`, a.Status)
		return
	}
	reason, calls := "stop", []any{}
	if a.Tool != "" {
		reason = "tool_calls"
		calls = append(calls, object{"index": 0, "id": fmt.Sprintf("call_%d", turn), "type": "function", "function": object{"name": a.Tool, "arguments": a.Args}})
	}
	if !stream {
		message := object{"role": "assistant", "content": a.Text}
		if len(calls) > 0 {
			message["tool_calls"] = calls
		}
		_ = json.NewEncoder(w).Encode(object{"id": "1", "object": "chat.completion", "choices": []any{object{"index": 0, "message": message, "finish_reason": reason}}})
		return
	}
	send := func(delta object, finish any) {
		event(w, object{"id": "1", "object": "chat.completion.chunk", "choices": []any{object{"index": 0, "delta": delta, "finish_reason": finish}}})
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for word := range strings.SplitAfterSeq(a.Text, " ") {
		send(object{"content": word}, nil)
		select {
		case <-r.Context().Done():
			return
		case <-time.After(a.Pause):
		}
	}
	if len(calls) > 0 {
		send(object{"tool_calls": calls}, nil)
	}
	send(object{}, reason)
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

// Real is the Memo of an installed tree, for a person who is not there.
type Real struct {
	t                   *testing.T
	root, Home, Runtime string
	env                 []string
	model               string

	mu    sync.Mutex
	cmd   *exec.Cmd
	ended chan struct{}
	log   bytes.Buffer
}

// NewReal prepares the Memo of the tree that MEMO_ROOT names, or skips the test.
// It uses a model and the socket of haled.
func NewReal(t *testing.T, model, haled string) *Real {
	t.Helper()
	root := os.Getenv("MEMO_ROOT")
	if root == "" {
		t.Skip("MEMO_ROOT names no tree with Memo")
	}
	dir := t.TempDir()
	m := &Real{t: t, root: root, Home: filepath.Join(dir, "home"), Runtime: filepath.Join(dir, "run"), model: model}
	if err := os.MkdirAll(m.Home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(m.Runtime, "memo"), 0o700); err != nil {
		t.Fatal(err)
	}
	m.env = []string{"HOME=" + m.Home, "USER=deniz", "LANG=tr_TR.UTF-8", "XDG_RUNTIME_DIR=" + m.Runtime, "PATH=" + root + "/usr/bin:/usr/bin:/bin",
		"KORTEKS_OS_MODE=1", "KORTEKS_SYSD_SOCKET=" + haled, "MEMO_TELEMETRY=off", "MEMO_CATALOG_PRELOAD=needed"}
	t.Cleanup(func() {
		m.Stop()
		if s := m.log.String(); t.Failed() {
			t.Logf("what Memo wrote:\n%s", s[max(0, len(s)-6000):])
		}
	})
	return m
}

// Setup is its program for that, Address the file with its address.
func (m *Real) Setup() string   { return filepath.Join(m.root, "usr/lib/memo/setup") }
func (m *Real) Address() string { return filepath.Join(m.Runtime, "memo", "address") }

// Run runs one of its programs and returns what that prints.
func (m *Real) Run(input string, command ...string) ([]byte, error) {
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Env, cmd.Stdin = m.env, strings.NewReader(input)
	return cmd.Output()
}

// Start does what systemd does for memo.service: it returns when Memo is ready.
func (m *Real) Start() error {
	bell := filepath.Join(m.Runtime, "notify")
	_ = os.Remove(bell)
	l, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: bell, Net: "unixgram"})
	if err != nil {
		return err
	}
	defer l.Close()
	// A port of its own: somebody else on this computer may use Memo as well.
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	_, port, _ := net.SplitHostPort(free.Addr().String())
	free.Close()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cmd, m.ended = exec.Command(filepath.Join(m.root, "usr/lib/memo/memo-backend"), "--headless", "--port="+port), make(chan struct{})
	m.cmd.Dir, m.cmd.Env, m.cmd.Stdout, m.cmd.Stderr = m.Home, append(m.env, "NOTIFY_SOCKET="+bell), &m.log, &m.log
	m.cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM} // also when the test is killed
	if err := m.cmd.Start(); err != nil {
		return err
	}
	go func(cmd *exec.Cmd, ended chan struct{}) { _ = cmd.Wait(); close(ended) }(m.cmd, m.ended)
	_ = l.SetReadDeadline(time.Now().Add(30 * time.Second))
	for buf := make([]byte, 4096); ; {
		n, err := l.Read(buf)
		if err != nil {
			return fmt.Errorf("Memo does not say that it is ready: %w", err)
		}
		if strings.Contains(string(buf[:n]), "READY=1") {
			return nil
		}
	}
}

// Connect gives it the model, as its window does.
func (m *Real) Connect() {
	m.t.Helper()
	m.put("/api/providers", object{"type": "custom", "name": "Pretend", "base_url": m.model + "/v1", "api_key": "pretend-key", "model": "pretend-1", "enabled": true})
	m.put("/api/providers/active", object{"provider": "Pretend"})
	m.put("/api/system-prompt/ui-language", object{"language": "tr"})
}

func (m *Real) put(path string, body object) {
	m.t.Helper()
	at, err := os.ReadFile(m.Address())
	if err != nil {
		m.t.Fatal(err)
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPut, strings.TrimSpace(string(at))+path, bytes.NewReader(raw))
	if err != nil {
		m.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if key, err := os.ReadFile(filepath.Join(filepath.Dir(m.Address()), "token")); err == nil {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(key)))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		m.t.Fatal(err)
	}
	defer resp.Body.Close()
	if said, _ := io.ReadAll(resp.Body); resp.StatusCode != http.StatusOK {
		m.t.Fatalf("%s: %d %s", path, resp.StatusCode, said)
	}
}

// Stop ends it as systemd does.
func (m *Real) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cmd == nil || m.cmd.Process == nil {
		return
	}
	_ = m.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-m.ended:
	case <-time.After(20 * time.Second):
		m.t.Error("Memo does not stop")
		_ = m.cmd.Process.Kill()
		<-m.ended
	}
	m.cmd = nil
}
