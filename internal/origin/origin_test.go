package origin

import (
	"os"
	"testing"
)

func TestInMemo(t *testing.T) {
	const person = "0::/user.slice/user-1000.slice/user@1000.service/"
	for group, want := range map[string]bool{
		person + "memo.slice/memo.service\n":                        true,
		person + "memo.slice/memo.service/tool-7.scope\n":           true,
		person + "app.slice/memo.service\n":                         true,
		person + "app.slice/app-org.kde.konsole@1.service\n":        false,
		person + "app.slice/app-com.memo.memo_flutter@1.service\n":  false, // its window, where a person clicks
		person + "app.slice/app-memo.service.notes@1.service\n":     false,
		person + "session.slice/hale-session.service\n":             false,
		"12:pids:/x\n0::/user.slice/a/memo.slice/other.service/y\n": true,
		"":     false,
		"0::/": false,
	} {
		if got := inMemo(group); got != want {
			t.Errorf("%q: %v", group, got)
		}
	}
}

func TestProgram(t *testing.T) {
	want, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if got := Program(int32(os.Getpid())); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := Program(1 << 30); got != "" || Memo(1<<30) || Memo(int32(os.Getpid())) {
		t.Errorf("got %q for nobody", got)
	}
}
