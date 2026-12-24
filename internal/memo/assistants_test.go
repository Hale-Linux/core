package memo

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAssistants(t *testing.T) {
	all, err := says(t, 200, `[{"id":"memo","name":"Memo","state":"ready"},{"id":"codex","name":"Codex","state":"sign-in"}]`).Assistants(t.Context())
	if err != nil || len(all) != 2 || all[1] != (Assistant{ID: "codex", Name: "Codex", State: "sign-in"}) {
		t.Errorf("%+v, %v", all, err)
	}
	if all, err := says(t, 404, "404 page not found").Assistants(t.Context()); err != nil || all != nil {
		t.Errorf("an older Memo: %v, %v", all, err)
	}
	for code, body := range map[int]string{500: "", 200: `{"error":"x"}`} {
		if _, err := says(t, code, body).Assistants(t.Context()); err == nil {
			t.Errorf("%d %s is a list", code, body)
		}
	}
}

// What cannot be asked is recognised by its code, in both places, and nothing else is.
func TestAssistantTurnedAway(t *testing.T) {
	for _, code := range []string{"assistant_not_ready", "assistant_unknown"} {
		body := `{"error":"no","error_code":"` + code + `"}`
		if _, err := says(t, 409, body).NewChat(t.Context(), "codex"); !errors.Is(err, ErrAssistant) {
			t.Errorf("a new chat: %v", err)
		}
		if _, err := says(t, 200, `data: {"error":"no","error_code":"`+code+`","done":true}`+"\n\n").Send(t.Context(), "c", "a", nil, nil); !errors.Is(err, ErrAssistant) {
			t.Errorf("a question: %v", err)
		}
	}
	if _, err := says(t, 500, "assistant_not_ready").NewChat(t.Context(), "codex"); err == nil || errors.Is(err, ErrAssistant) {
		t.Errorf("got %v", err)
	}
	if _, err := says(t, 200, `data: {"error":"assistant_not_ready","done":true}`+"\n\n").Send(t.Context(), "c", "a", nil, nil); err == nil || errors.Is(err, ErrAssistant) {
		t.Errorf("got %v", err)
	}
}

// Memo itself is not named: an older one would not know the word.
func TestNewChatNames(t *testing.T) {
	for who, want := range map[string]string{Own: `{"activate":false}`, "codex": `{"activate":false,"assistant":"codex"}`} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if raw, _ := io.ReadAll(r.Body); string(raw) != want {
				t.Errorf("sent %s, want %s", raw, want)
			}
			_, _ = io.WriteString(w, `{"id":"x"}`)
		}))
		if _, err := New(s.URL, "").NewChat(t.Context(), who); err != nil {
			t.Error(err)
		}
		s.Close()
	}
}
