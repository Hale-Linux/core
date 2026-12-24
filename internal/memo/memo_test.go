package memo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAddress(t *testing.T) {
	file := filepath.Join(t.TempDir(), "address")
	for content, want := range map[string]string{
		"http://127.0.0.1:8093\n": "http://127.0.0.1:8093",
		"http://[::1]:8093/":      "http://[::1]:8093",
		"":                        "", "http://192.168.1.5:80": "", "https://127.0.0.1:1": "", "http://localhost:80": "", "http://127.0.0.1": "",
		"http://a:b@127.0.0.1:80": "", "http://127.0.0.1:80/x": "", "file:///etc/passwd": "", "http://127.0.0.1:80\nhttp://1.1.1.1:80": "",
		"http://127.0.0.1:80" + strings.Repeat("0", 1000): "",
	} {
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := Address(file); got != want || (err == nil) != (want != "") {
			t.Errorf("%.40q: %q, %v", content, got, err)
		}
	}
	if _, err := Address(file + "x"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("got %v", err)
	}
}

// diary writes down what a listener hears.
type diary struct{ lines []string }

func (d *diary) add(format string, args ...any) {
	d.lines = append(d.lines, fmt.Sprintf(format, args...))
}
func (d *diary) Text(s string)    { d.add("text %s", s) }
func (d *diary) Thought(s string) { d.add("thought %s", s) }
func (d *diary) Aside()           { d.add("aside") }
func (d *diary) Step(s Step) {
	d.add("step %s %s %s/%s ask=%s found=%s", s.ID, s.State, s.Tool, s.Action, s.Ask, s.Found)
}

func say(text string) string { return line(map[string]any{"content": text}) }

func act(e map[string]any) string {
	raw, _ := json.Marshal(e)
	return line(map[string]any{"content": string(raw), "finish_reason": "agent_event"})
}

func line(v any) string {
	raw, _ := json.Marshal(v)
	return "data: " + string(raw) + "\n\n"
}

func step(id, state, found string) map[string]any {
	return map[string]any{"id": id, "state": state, "found": found}
}

const args = `{"action":"logs","args":{"unit":"iwd"}}`

func server(t *testing.T, path, body string) *Client {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != path {
			http.Error(w, "wrong path "+r.URL.RequestURI(), http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	return New(s.URL)
}

func TestSend(t *testing.T) {
	const done = `data: {"done":true,"finish_reason":"stop"}` + "\n\n"
	for name, c := range map[string]struct {
		stream, answer string
		heard          []string
		err            string
	}{
		"a chat": {say("Mer") + say("haba.") + line(map[string]any{"content": "12", "finish_reason": "usage"}) + done, "Merhaba.", []string{"text Mer", "text haba."}, ""},
		"work, live": {": beat\n\n" + line(map[string]any{"thinking": "hm"}) +
			act(map[string]any{"type": "narration_delta", "content": "Önce "}) + act(map[string]any{"type": "narration_delta", "content": "bakayım."}) +
			act(map[string]any{"type": "narration", "content": "Önce bakayım."}) +
			act(map[string]any{"type": "tool_executing", "tool": "sys_systemd_manage", "args": args, "step": step("s1", "working", "")}) +
			act(map[string]any{"type": "tool_result", "tool": "sys_systemd_manage", "args": args, "result": "x", "step": step("s1", "done", "")}) +
			act(map[string]any{"type": "narration_delta", "content": "Yedi kez kopmuş."}) +
			act(map[string]any{"type": "narration", "content": "Yedi kez kopmuş.", "step": step("s1", "done", "Yedi kez kopmuş.")}) +
			act(map[string]any{"type": "permission_request", "request_id": "r9", "tool": "run_command", "args": `{"command":"ls"}`, "step": step("s2", "waiting", "")}) +
			act(map[string]any{"type": "permission_denied", "tool": "run_command", "step": step("s2", "refused", "")}) +
			act(map[string]any{"type": "narration_delta", "content": "Kart "}) + act(map[string]any{"type": "narration_delta", "content": "uyuyor."}) +
			say("Kart uyuyor.") + act(map[string]any{"type": "final_response", "content": "Kart uyuyor."}) + done,
			"Kart uyuyor.", []string{"thought hm", "text Önce ", "text bakayım.", "aside", "step s1 working sys_systemd_manage/logs ask= found=", "step s1 done sys_systemd_manage/logs ask= found=",
				"text Yedi kez kopmuş.", "aside", "step s1 done sys_systemd_manage/logs ask= found=Yedi kez kopmuş.", "step s2 waiting run_command/ ask=r9 found=", "step s2 refused run_command/ ask= found=",
				"text Kart ", "text uyuyor."}, ""},
		"work, not live": {act(map[string]any{"type": "tool_executing", "tool": "web_search", "args": `{}`, "step": step("a", "working", "")}) +
			say("Bitti.") + act(map[string]any{"type": "final_response", "content": "Bitti."}) + done, "Bitti.", []string{"step a working web_search/ ask= found=", "text Bitti."}, ""},
		"the end is longer": {act(map[string]any{"type": "narration_delta", "content": "Bir"}) + say("Bir, iki.") + done, "Bir, iki.", []string{"text Bir", "text , iki."}, ""},
		"the end differs":   {act(map[string]any{"type": "narration_delta", "content": "<tool>Bir"}) + say("Bir.") + done, "Bir.", []string{"text <tool>Bir", "aside", "text Bir."}, ""},
		"an error":          {say("A") + line(map[string]any{"error": "⚠️ status 401: bad key", "done": true}), "", []string{"text A"}, "⚠️ status 401: bad key"},
		"it stops":          {say("A"), "", []string{"text A"}, "unexpected EOF"},
		"noise":             {"data: nonsense\n\nevent: x\ndata: 7\n\n" + act(map[string]any{"type": "tool_executing", "tool": "load_tools"}) + done, "", nil, ""},
	} {
		d := &diary{}
		answer, err := server(t, "/api/send/stream", c.stream).Send(t.Context(), "c1", "soru", d)
		if answer != c.answer || (err == nil) != (c.err == "") || err != nil && err.Error() != c.err {
			t.Errorf("%s: %q, %v", name, answer, err)
		}
		if got, want := strings.Join(d.lines, "\n"), strings.Join(c.heard, "\n"); got != want {
			t.Errorf("%s: heard\n%s\nwant\n%s", name, got, want)
		}
	}
}

// Ending the request closes the connection: that is how the assistant hears that
// it should stop.
func TestSendStops(t *testing.T) {
	gone := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // only then does the server watch the connection
		_, _ = io.WriteString(w, say("A"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(gone)
	}))
	defer s.Close()
	why := errors.New("the person said stop")
	ctx, cancel := context.WithCancelCause(t.Context())
	time.AfterFunc(50*time.Millisecond, func() { cancel(why) })
	if _, err := New(s.URL).Send(ctx, "c", "m", &diary{}); !errors.Is(err, why) {
		t.Errorf("got %v", err)
	}
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Error("the assistant goes on")
	}
}

func TestFollowAndCalls(t *testing.T) {
	var heard []Activity
	c := server(t, "/api/mascot/activity?stream=1", line(Activity{State: "idle"})+line(Activity{State: "tool", Tool: "web_search"}))
	if err := c.Follow(t.Context(), func(a Activity) { heard = append(heard, a) }); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("it ended with %v", err)
	}
	if len(heard) != 2 || heard[1] != (Activity{State: "tool", Tool: "web_search"}) {
		t.Errorf("heard %+v", heard)
	}
	if id, err := server(t, "/api/chats/new", `{"id":"abc"}`).NewChat(t.Context()); id != "abc" || err != nil {
		t.Errorf("%q, %v", id, err)
	}
	if _, err := server(t, "/api/chats/new", `{}`).NewChat(t.Context()); err == nil {
		t.Error("a chat without a name")
	}
	refused := (*StatusError)(nil)
	if err := server(t, "/elsewhere", "").Permit(t.Context(), "r", true); !errors.As(err, &refused) || refused.Code != 404 {
		t.Errorf("got %v", err)
	}
	if _, err := server(t, "/api/send/stream", "data: "+strings.Repeat("x", maxLine+10)).Send(t.Context(), "c", "m", &diary{}); err == nil {
		t.Error("an endless line was read")
	}
}
