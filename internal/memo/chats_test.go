package memo

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// says is an assistant that answers everything the same way.
func says(t *testing.T, code int, body string) *Client {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	return New(s.URL, "")
}

func TestChats(t *testing.T) {
	all, err := says(t, 200, `[{"id":"a","title":"New Chat","updated_at":"2026-12-24 10:05","msg_count":2,"pinned":true},{"id":"b","title":"Pil","updated_at":"?","assistant":"codex"},{"title":"no id"}]`).Chats(t.Context())
	if err != nil || len(all) != 2 || all[0] != (Chat{ID: "a", Assistant: Own, Messages: 2, Changed: time.Date(2026, 12, 24, 10, 5, 0, 0, time.Local)}) || all[1] != (Chat{ID: "b", Title: "Pil", Assistant: "codex"}) {
		t.Errorf("%+v, %v", all, err)
	}
	if all, err := says(t, 200, "null").Chats(t.Context()); err != nil || all != nil {
		t.Errorf("none: %v, %v", all, err)
	}
	for _, broken := range []string{"", "{}", `[{"id":"a"}`, `[{"id":1}]`, "<html>"} {
		if _, err := says(t, 200, broken).Chats(t.Context()); err == nil {
			t.Errorf("%q is taken for a list", broken)
		}
	}
}

func TestHistory(t *testing.T) {
	long := strings.Repeat("ş", maxText)
	all, err := says(t, 200, `[{"role":"system","content":"x"},{"role":"user","content":"bak","image_path":"/p","more_images":["/q","/r"],"sent_at":"2026-12-24T10:05:00+03:00"},
		{"role":"assistant","content":"`+long+`","agent_events":[null,{"type":"tool_executing","tool":"read_file","args":{"path":"/a"},"step":{"id":"1","state":"working"}},
		{"type":"tool_result","step":{"id":"1","state":"done","found":"boş"}},7]}]`).History(t.Context(), "a", 10)
	if err != nil || len(all) != 2 {
		t.Fatalf("%d, %v", len(all), err)
	}
	if s := all[0]; s.Mine || s.Text != "bak" || !slices.Equal(s.Pictures, []string{"/p", "/q", "/r"}) || s.Time.Unix() != 1798095900 {
		t.Errorf("%+v", s)
	}
	if s := all[1]; !s.Mine || len(s.Text) > maxText+3 || !s.Time.IsZero() || len(s.Steps) != 1 || s.Steps[0].Tool != "read_file" || s.Steps[0].State != StepDone || s.Steps[0].Found != "boş" {
		t.Errorf("%d bytes, %+v", len(s.Text), s.Steps)
	}
	if _, err := says(t, 404, "chat not found").History(t.Context(), "a", 10); !errors.Is(err, ErrNoChat) {
		t.Error(err)
	}
	if err := says(t, 500, "session not found: a").DeleteChat(t.Context(), "a"); !errors.Is(err, ErrNoChat) {
		t.Error(err)
	}
	if err := says(t, 500, "disk full").DeleteChat(t.Context(), "a"); err == nil || errors.Is(err, ErrNoChat) {
		t.Error(err)
	}
}

// Somebody can write the sentence about a missing chat in an answer or an error of
// a model. Only with the id at its end it is meant.
func TestMissing(t *testing.T) {
	for said, want := range map[string]bool{"sohbet bulunamadı: c1": true, "chat not found: c1": true, "chat not found: c2": false, "quota of c1": false} {
		if err := missing(&RemoteError{said}, "c1"); errors.Is(err, ErrNoChat) != want {
			t.Errorf("%q: %v", said, err)
		}
	}
}

func TestPicture(t *testing.T) {
	raw := bytes.Repeat([]byte("picture"), 5000)
	data := fmt.Sprintf(`{"data":"data:image/png;base64,%s"}`, base64.StdEncoding.EncodeToString(raw))
	var out bytes.Buffer
	if err := says(t, 200, data).Picture(t.Context(), "/p", &out, int64(len(raw))); err != nil || !bytes.Equal(out.Bytes(), raw) {
		t.Errorf("%d bytes, %v", out.Len(), err)
	}
	if err := says(t, 200, data).Picture(t.Context(), "/p", io.Discard, int64(len(raw))-1); !errors.Is(err, ErrTooLarge) {
		t.Error(err)
	}
	for _, broken := range []string{"", `{"data":""}`, data[:len(data)-2], data[:3000], `{"data":"data:image/png;base64,%%%%"}`} {
		if err := says(t, 200, broken).Picture(t.Context(), "/p", io.Discard, 1<<20); err == nil {
			t.Errorf("%.40q is taken for a picture", broken)
		}
	}
}

// The upload is a form like that of a browser, with its length known before, and
// can be sent a second time.
func TestForm(t *testing.T) {
	body, err := form("c1", "bak\nşuna", []File{{Name: `a"b.png`, Size: 3, Content: strings.NewReader("one")}, {Name: "ş.jpg", Size: 2, Content: strings.NewReader("two")}})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		r := httptest.NewRequest(http.MethodPost, "/", body.open())
		r.Header.Set("Content-Type", body.kind)
		raw, _ := io.ReadAll(body.open())
		if int64(len(raw)) != body.size {
			t.Errorf("%d bytes, announced %d", len(raw), body.size)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		files := r.MultipartForm.File["file"]
		if r.FormValue("chat_id") != "c1" || r.FormValue("message") != "bak\nşuna" || len(files) != 2 || files[0].Filename != `a"b.png` || files[1].Filename != "ş.jpg" || files[1].Size != 2 {
			t.Errorf("%+v", r.MultipartForm)
		}
	}
}
