package action

import (
	"errors"
	"strings"
	"testing"

	"github.com/Hale-Linux/core/internal/api"
)

// A job that went well can leave a service off. What is said afterwards is what is
// true then.
func TestWhatAServiceJobCameTo(t *testing.T) {
	const radio = "ConditionPathIsDirectory=/sys/class/bluetooth"
	for _, c := range []struct {
		verb string
		unit Unit
		said string
		ok   bool
	}{
		{"restart", Unit{Active: "active", Sub: "running", Result: "success"}, "Yeniden açıldı, çalışıyor.", true},
		{"start", Unit{Active: "active", Sub: "waiting"}, "Çalışıyor.", true}, // a timer
		{"start", Unit{Active: "inactive", Result: "success"}, "İşini yapıp bitirdi.", true},
		{"start", Unit{Active: "active", Sub: "exited", Result: "success"}, "İşini yapıp bitirdi.", true},
		{"restart", Unit{Active: "inactive", Result: "success", Unmet: []string{radio}}, "Bu bilgisayarda Bluetooth yok, hizmet açılmadı.", false},
		{"start", Unit{Active: "inactive", Result: "success", Unmet: []string{"ConditionPathIsDirectory=!/sys/class/bluetooth"}}, "Hizmet açılmadı, çalışma koşulu bu bilgisayarda sağlanmıyor.", false},
		{"start", Unit{Active: "active", Sub: "running", Unmet: []string{radio}}, "Çalışıyor.", true}, // from an earlier time
		{"start", Unit{Active: "failed", Result: "exit-code"}, "", false},
		{"restart", Unit{Active: "activating", Sub: "auto-restart", Result: "exit-code"}, "", false},
		{"start", Unit{Active: "inactive"}, "", false},
		{"stop", Unit{Active: "inactive", Result: "success"}, "Artık çalışmıyor.", true},
		{"stop", Unit{Active: "active", Sub: "running"}, "", false},
		{"enable", Unit{Active: "inactive", File: "enabled"}, "Bilgisayar her açıldığında başlayacak.", true},
		{"enable", Unit{Active: "inactive", File: "enabled", Unmet: []string{radio}}, "Bilgisayar her açıldığında denenecek, ama bu bilgisayarda Bluetooth yok.", true},
		{"enable", Unit{Active: "inactive", File: "enabled", Unmet: []string{SomeCondition}}, "Bilgisayar her açıldığında denenecek, ama çalışma koşulu şu an sağlanmıyor.", true},
		{"enable", Unit{File: "disabled"}, "", false},
		{"disable", Unit{File: "disabled"}, "Bilgisayar açılırken artık başlamayacak.", true},
	} {
		said, ok := came(c.verb, c.unit)
		if said.TR != c.said || ok != c.ok || (said.EN == "") != (said.TR == "") {
			t.Errorf("%s %+v: %+v, %t", c.verb, c.unit, said, ok)
		}
	}

	f := newFake(t)
	f.lookup(f.units, "bluetooth.service").Unmet = []string{radio}
	_, p, err := plan(t, f, api.Request{Tool: toolServices, Action: "restart", Args: args{"unit": "bluetooth"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	var problem *Problem
	if _, err = do(t, p); !errors.As(err, &problem) || problem.Text.TR != "Bu bilgisayarda Bluetooth yok, hizmet açılmadı." || !strings.Contains(problem.Output, "not met: "+radio) {
		t.Errorf("got %+v", err)
	}
	// The person's own service manager only tells that there was something.
	if u := parseUnit("Id=x.service\nConditionResult=no\nConditionTimestamp=@1798037889\n"); len(u.Unmet) != 1 {
		t.Errorf("%+v", u)
	}
	for _, never := range []string{"Id=x.service\nConditionResult=no\nConditionTimestamp=\n", "Id=x.service\nConditionResult=yes\nConditionTimestamp=@1798037889\n"} {
		if u := parseUnit(never); u.Unmet != nil {
			t.Errorf("%q: %+v", never, u)
		}
	}
}
