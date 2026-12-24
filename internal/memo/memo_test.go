package memo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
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

// The key is read for every request, and once more when it is refused: it is a new
// one whenever the assistant starts. Without the file nothing is sent.
func TestKey(t *testing.T) {
	first, second := strings.Repeat("a1", 32), strings.Repeat("b2", 32)
	file := KeyFile(filepath.Join(t.TempDir(), "address"))
	write := func(s string) {
		if err := os.WriteFile(file, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var heard []string
	asks, meanwhile := "", func() {}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		heard = append(heard, r.Header.Get("Authorization")+" "+string(raw))
		if asks != "" && r.Header.Get("Authorization") != "Bearer "+asks {
			meanwhile()
			http.Error(w, "no key", http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"id":"1"}`)
	}))
	defer s.Close()
	c := New(s.URL, file)
	try := func(name string, works bool, want ...string) {
		t.Helper()
		heard = nil
		_, err := c.NewChat(t.Context(), Own)
		for i := range want {
			want[i] = strings.TrimSpace(want[i]) + ` {"activate":false}`
			if !strings.HasPrefix(want[i], "Bearer") {
				want[i] = " " + strings.TrimSpace(want[i])
			}
		}
		if (err == nil) != works || !slices.Equal(heard, want) {
			t.Errorf("%s: %v, sent %q, want %q", name, err, heard, want)
		}
	}
	try("one without keys", true, "")
	write(first + "\n")
	try("one that does not ask for it yet", true, "Bearer "+first)
	asks = first
	try("the key", true, "Bearer "+first)
	asks, meanwhile = second, func() { write(second) }
	try("it started anew in between", true, "Bearer "+first, "Bearer "+second)
	asks, meanwhile = strings.Repeat("c3", 32), func() {}
	try("the wrong key is not tried for ever", false, "Bearer "+second)
	for _, odd := range []string{"", "short", first + "a1", strings.Repeat("x", 64), first + "\r\nHost: elsewhere"} {
		write(odd)
		try("not a key", false, "")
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
	d.add("step %s %s %s/%s %s ask=%s found=%s", s.ID, s.State, s.Tool, s.Action, s.Args, s.Ask, s.Found)
}

func say(text string) string { return line(map[string]any{"content": text}) }

func act(e map[string]any) string {
	raw, _ := json.Marshal(e)
	return line(map[string]any{"content": string(raw), "finish_reason": "agent_event"})
}

func delta(text string) string {
	return act(map[string]any{"type": "narration_delta", "content": text})
}
func final(text string) string { return act(map[string]any{"type": "final_response", "content": text}) }

func line(v any) string {
	raw, _ := json.Marshal(v)
	return "data: " + string(raw) + "\n\n"
}

func step(id, state, found string) map[string]any {
	return map[string]any{"id": id, "state": state, "found": found}
}

var (
	args = map[string]any{"action": "logs", "unit": "iwd"}
	list = map[string]any{"command": "ls"}
)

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
	return New(s.URL, "")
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
			act(map[string]any{"type": "permission_request", "request_id": "r9", "tool": "run_command", "args": list, "step": step("s2", "waiting", "")}) +
			act(map[string]any{"type": "permission_denied", "tool": "run_command", "step": step("s2", "refused", "")}) +
			act(map[string]any{"type": "narration_delta", "content": "Kart "}) + act(map[string]any{"type": "narration_delta", "content": "uyuyor."}) +
			say("Kart uyuyor.") + act(map[string]any{"type": "final_response", "content": "Kart uyuyor."}) + done,
			"Kart uyuyor.", []string{"thought hm", "text Önce ", "text bakayım.", "aside", `step s1 working sys_systemd_manage/logs {"action":"logs","unit":"iwd"} ask= found=`, `step s1 done sys_systemd_manage/logs {"action":"logs","unit":"iwd"} ask= found=`,
				"text Yedi kez kopmuş.", "aside", `step s1 done sys_systemd_manage/logs {"action":"logs","unit":"iwd"} ask= found=Yedi kez kopmuş.`, `step s2 waiting run_command/ {"command":"ls"} ask=r9 found=`, `step s2 refused run_command/ {"command":"ls"} ask= found=`,
				"text Kart ", "text uyuyor."}, ""},
		"work, not live": {act(map[string]any{"type": "tool_executing", "tool": "web_search", "args": map[string]any{}, "step": step("a", "working", "")}) +
			say("Bitti.") + act(map[string]any{"type": "final_response", "content": "Bitti."}) + done, "Bitti.", []string{"step a working web_search/ {} ask= found=", "text Bitti."}, ""},
		"the event first":           {delta("Mer") + delta("haba.") + final("Merhaba.") + say("Merhaba.") + done, "Merhaba.", []string{"text Mer", "text haba."}, ""},
		"the text first":            {delta("Mer") + delta("haba. ") + say("Merhaba.") + final("Merhaba.") + done, "Merhaba. ", []string{"text Mer", "text haba. "}, ""},
		"not live, the event first": {final("Merhaba.") + say("Merhaba.") + done, "Merhaba.", []string{"text Merhaba."}, ""},
		"repeated in pieces":        {delta("Merhaba.") + final("Merhaba.") + say("Mer") + say("haba.") + done, "Merhaba.", []string{"text Merhaba."}, ""},
		"with something added":      {delta("Merhaba.") + final("Merhaba.") + say("Merhaba. Kaynak: x") + done, "Merhaba. Kaynak: x", []string{"text Merhaba.", "text  Kaynak: x"}, ""},
		"the same word twice":       {say("ha") + say("ha") + final("haha") + done, "haha", []string{"text ha", "text ha"}, ""},
		"the end is longer":         {act(map[string]any{"type": "narration_delta", "content": "Bir"}) + say("Bir, iki.") + done, "Bir, iki.", []string{"text Bir", "text , iki."}, ""},
		"the end differs":           {act(map[string]any{"type": "narration_delta", "content": "<tool>Bir"}) + say("Bir.") + done, "Bir.", []string{"text <tool>Bir", "aside", "text Bir."}, ""},
		"an error":                  {say("A") + line(map[string]any{"error": "⚠️ status 401: bad key", "done": true}), "", []string{"text A"}, "⚠️ status 401: bad key"},
		"it stops":                  {say("A"), "", []string{"text A"}, "unexpected EOF"},
		"noise":                     {"data: nonsense\n\nevent: x\ndata: 7\n\n" + act(map[string]any{"type": "tool_executing", "tool": "load_tools"}) + done, "", nil, ""},
	} {
		d := &diary{}
		answer, err := server(t, "/api/send/stream", c.stream).Send(t.Context(), "c1", "soru", nil, d)
		if answer != c.answer || (err == nil) != (c.err == "") || err != nil && err.Error() != c.err {
			t.Errorf("%s: %q, %v", name, answer, err)
		}
		if got, want := strings.Join(d.lines, "\n"), strings.Join(c.heard, "\n"); got != want {
			t.Errorf("%s: heard\n%s\nwant\n%s", name, got, want)
		}
	}
}

// The assistant goes on when nobody listens, so it has to be told to stop.
func TestSendStops(t *testing.T) {
	gone := make(chan string, 1)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		said, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/api/chats/stop" {
			gone <- string(said)
			return
		}
		_, _ = io.WriteString(w, say("A"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer s.Close()
	why := errors.New("the person said stop")
	ctx, cancel := context.WithCancelCause(t.Context())
	time.AfterFunc(50*time.Millisecond, func() { cancel(why) })
	if _, err := New(s.URL, "").Send(ctx, "c", "m", nil, &diary{}); !errors.Is(err, why) {
		t.Errorf("got %v", err)
	}
	select {
	case said := <-gone:
		if said != `{"chat_id":"c"}` {
			t.Errorf("it was told to stop %s", said)
		}
	default:
		t.Error("Memo goes on")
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
	if id, err := server(t, "/api/chats/new", `{"id":"abc"}`).NewChat(t.Context(), Own); id != "abc" || err != nil {
		t.Errorf("%q, %v", id, err)
	}
	if _, err := server(t, "/api/chats/new", `{}`).NewChat(t.Context(), Own); err == nil {
		t.Error("a chat without a name")
	}
	refused := (*StatusError)(nil)
	if err := server(t, "/elsewhere", "").Permit(t.Context(), "r", true); !errors.As(err, &refused) || refused.Code != 404 {
		t.Errorf("got %v", err)
	}
	if _, err := server(t, "/api/send/stream", "data: "+strings.Repeat("x", maxLine+10)).Send(t.Context(), "c", "m", nil, &diary{}); err == nil {
		t.Error("an endless line was read")
	}
}

// An assistant that hangs is not waited for all day.
func TestSendGivesUp(t *testing.T) {
	defer func(old time.Duration) { silence = old }(silence)
	silence = 300 * time.Millisecond
	for name, speaks := range map[string]bool{"at once": false, "after a word": true} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			if speaks {
				for range 4 { // longer than the limit in all, but never silent for that long
					_, _ = io.WriteString(w, line(map[string]any{"finish_reason": "heartbeat"}))
					w.(http.Flusher).Flush()
					time.Sleep(100 * time.Millisecond)
				}
				_, _ = io.WriteString(w, say("A"))
				w.(http.Flusher).Flush()
			}
			<-r.Context().Done()
		}))
		d := &diary{}
		_, err := New(s.URL, "").Send(t.Context(), "c", "m", nil, d)
		if !errors.Is(err, ErrSilent) && !strings.Contains(fmt.Sprint(err), "timeout awaiting response headers") {
			t.Errorf("%s: got %v", name, err)
		}
		if speaks != (len(d.lines) == 1) {
			t.Errorf("%s: heard %v", name, d.lines)
		}
		s.Close()
	}
}

// The kernel's table of an ordinary computer, with a program of root at 631, one
// of the person at 8093 and one at every address at 8094.
const table = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:0277 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 24519 1 0000000000000000 100 0 0 10 0
   1: 0100007F:1F9D 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 91375 1 0000000000000000 100 0 0 10 0
   2: 00000000:1F9E 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1001        0 91376 1 0000000000000000 100 0 0 10 0
   3: 0100007F:9A2C 0100007F:1F9D 01 00000000:00000000 00:00000000 00000000  1002        0 91377 1 0000000000000000 20 4 30 10 -1
   4: 0200007F:1F9D 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1003        0 91378 1 0000000000000000 100 0 0 10 0
`

func TestListeners(t *testing.T) {
	for at, want := range map[string][]int{"127.0.0.1:631": {0}, "127.0.0.1:8093": {1000}, "127.0.0.1:8094": {1001}, "127.0.0.2:8093": {1003}, "127.0.0.1:39468": nil, "127.0.0.1:1": nil} {
		if got, err := listeners(strings.NewReader(table), netip.MustParseAddrPort(at)); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %v, %v", at, got, err)
		}
	}
	const six = "x\n 0: 00000000000000000000000001000000:1F9D 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000 1000 0 1 1 0 100 0 0 10 0\n"
	if got, err := listeners(strings.NewReader(six), netip.MustParseAddrPort("[::1]:8093")); err != nil || !slices.Equal(got, []int{1000}) {
		t.Errorf("::1: %v, %v", got, err)
	}
}
