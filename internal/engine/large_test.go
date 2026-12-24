package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Hale-Linux/core/internal/api"
)

func widget(main string) api.Request {
	return api.Request{Tool: "sys_kde_control", Action: "design_widget_put", Args: map[string]string{"name": "saat", "files": `{"main.qml":"` + main + `","widget.json":"{}"}`}}
}

// A source stays out of the journal, can be taken back, and a failed one has to be
// sent again by whoever has it.
func TestLargeStaysOutOfTheJournal(t *testing.T) {
	b := newBench(t)
	a := b.send(memo, widget("secretsauce"+strings.Repeat("a", 200<<10)))
	if a.Status != api.StatusOK || !a.UndoAvailable {
		t.Fatalf("%+v", a)
	}
	a = b.send(memo, widget("secretsauce, late"))
	if a.Status != api.StatusFailed || !strings.Contains(a.Output, "too late") {
		t.Fatalf("%+v", a)
	}
	failed := b.Events(memo, 1, 0)[0]
	if failed.State != api.StateFailed {
		t.Fatalf("%+v", failed)
	}
	if a := b.retry(memo, failed.ID); a.Status != api.StatusDenied || a.Text != askAnew {
		t.Errorf("%+v", a)
	}
	files, _ := filepath.Glob(filepath.Join(b.dir, "*.jsonl"))
	if len(files) == 0 {
		t.Fatal("where is the journal?")
	}
	for _, name := range files {
		raw, err := os.ReadFile(name)
		if err != nil || strings.Contains(string(raw), "secretsauce") || !strings.Contains(string(raw), `"name":"saat"`) {
			t.Errorf("%s: %v\n%.500s", name, err, raw)
		}
	}
}

func TestLongAnswerIsWhole(t *testing.T) {
	b := newBench(t)
	a := b.send(memo, api.Request{Tool: "sys_kde_control", Action: "design_widget_show", Args: map[string]string{"name": "saat"}})
	if a.Status != api.StatusOK || !strings.HasPrefix(a.Output, `{"ok"`) || len(a.Output) < 300<<10 {
		t.Errorf("%s %.100s", a.Status, a.Output)
	}
}
