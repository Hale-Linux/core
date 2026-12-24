package session

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadStatus(t *testing.T) {
	catalogue := filepath.Join(t.TempDir(), "setup.json")
	if err := os.WriteFile(catalogue, []byte(`{"version":1,"free":{"provider":"kilo","name":"Kilo","model":"kilo-auto/free"},
		"providers":[{"id":"gemini","name":"Google Gemini","model":"x"},{"id":"openrouter","name":"OpenRouter"}],"models":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for status, want := range map[string]Model{
		`{"ok":true,"configured":true,"mode":"free","provider":"kilo","model":"kilo-auto/free"}`:               {true, "free", "Kilo"},
		`{"ok":true,"configured":true,"mode":"key","provider":"gemini","model":"gemini-3.8-flash"}`:            {true, "key", "Google Gemini, gemini-3.8-flash"},
		`{"ok":true,"configured":true,"mode":"key","provider":"openai-compatible","model":"my-model"}`:         {true, "key", "openai-compatible, my-model"},
		`{"ok":true,"configured":true,"mode":"key","provider":"openrouter"}`:                                   {true, "key", "OpenRouter"},
		`{"ok":true,"configured":true,"mode":"key","model":"my-model"}`:                                        {true, "key", "my-model"},
		`{"ok":true,"configured":true,"mode":"local","provider":"local","model":"Gemma-4-E4B-it-Q4_K_M.gguf"}`: {true, "local", "Gemma-4-E4B-it-Q4_K_M"},
		`{"ok":true,"configured":true,"mode":"local","provider":"local","model":"a\nb"}`:                       {true, "local", "a b"},
		`{"ok":true,"configured":true}`:                                                                         {Configured: true}, // an older one
		`{"ok":true,"configured":true,"mode":"telepathy","model":"x"}`:                                          {Configured: true},
		`{"ok":true,"configured":false,"mode":"key","provider":"gemini"}`:                                       {},
		`{"ok":true,"configured":false,"problem":{"code":"unreadable","tr":"Okunamadı.","en":"Not readable."}}`: {},
	} {
		if got, err := readStatus([]byte(status), catalogue); err != nil || got != want {
			t.Errorf("%s: got %+v, %v", status, got, err)
		}
	}
	for _, status := range []string{"", "null", "[]", "{}", `{"configured":"yes"}`, "Memo 4.2"} {
		if got, err := readStatus([]byte(status), catalogue); err == nil || got.Configured {
			t.Errorf("%q: got %+v, %v", status, got, err)
		}
	}
	// Without the catalogue there is still something to show.
	if got, err := readStatus([]byte(`{"configured":true,"mode":"free","provider":"kilo"}`), "/nowhere"); err != nil || got.Name != "kilo" {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestModelIsKept(t *testing.T) {
	r := setUp(t)
	want := Model{true, "key", "Google Gemini, gemini-3.8-flash"}
	r.soon("the desktop knows the model", func() bool { return r.desk.view().Model == want })
	if got, sure := r.Place.known(); got != want || !sure {
		t.Errorf("the next session knows %+v, %v", got, sure)
	}
	// What is not installed any more has no model either.
	if err := os.Remove(r.Place.Setup); err != nil {
		t.Fatal(err)
	}
	if v := r.View(); v.Model != (Model{}) {
		t.Errorf("got %+v", v.Model)
	}
}
