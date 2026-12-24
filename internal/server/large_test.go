package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Hale-Linux/core/internal/api"
)

func large(t *testing.T, tool, action, main string) string {
	t.Helper()
	files, _ := json.Marshal(map[string]string{"main.qml": main, "widget.json": "{}"})
	raw, err := json.Marshal(api.Request{Tool: tool, Action: action, Args: map[string]string{"name": "saat", "files": string(files)}})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// Only the source of a widget may be large, on the way of the assistant.
func TestLargeRequests(t *testing.T) {
	r := newRig(t)
	const kde, put = "sys_kde_control", "design_widget_put"
	text := strings.Repeat("a", 200<<10)
	for _, c := range []struct {
		name, path, body string
		code             int
	}{
		{"a source", "/v1/execute", large(t, kde, put, text), 200},
		{"too much text", "/v1/execute", large(t, kde, put, text+text), 400},
		{"beyond everything", "/v1/execute", large(t, kde, put, strings.Repeat("a", maxLarge)), 413},
		{"another action", "/v1/execute", large(t, kde, "design_apply", text), 413},
		{"no action", "/v1/execute", large(t, "x", "y", text), 413},
		{"another way", "/v1/rollback", large(t, kde, put, text), 413},
	} {
		if code, said := r.post(c.path, c.body); code != c.code {
			t.Errorf("%s: %d %.200s", c.name, code, said)
		}
	}
	// Who does not say how much is coming gets the usual limit.
	res, err := r.client.Post("http://haled/v1/execute", "application/json", io.MultiReader(strings.NewReader(large(t, kde, put, text))))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("without a length: %d", res.StatusCode)
	}
	if done := r.Done(); len(done) != 1 || !strings.HasPrefix(done[0], "put saat: ") {
		t.Errorf("done: %q", done)
	}
	if len(reading) != 0 {
		t.Error("a place for large requests is not given back")
	}
}
