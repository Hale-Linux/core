package text

import (
	"strings"
	"testing"
)

func TestLang(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"nothing set", nil, "en"},
		{"turkish", map[string]string{"LANG": "tr_TR.UTF-8"}, "tr"},
		{"short form", map[string]string{"LANG": "tr"}, "tr"},
		{"other language that starts alike", map[string]string{"LANG": "trv_TW.UTF-8"}, "en"},
		{"messages win over LANG", map[string]string{"LANG": "en_US.UTF-8", "LC_MESSAGES": "tr_TR.UTF-8"}, "tr"},
		{"LC_ALL wins", map[string]string{"LANG": "tr_TR.UTF-8", "LC_ALL": "de_DE.UTF-8"}, "en"},
		{"LANGUAGE list", map[string]string{"LANG": "en_US.UTF-8", "LANGUAGE": "tr:en"}, "tr"},
		{"LANGUAGE is ignored without a locale", map[string]string{"LANGUAGE": "tr"}, "en"},
		{"plain C with LANGUAGE", map[string]string{"LANG": "C.UTF-8", "LANGUAGE": "tr"}, "en"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Lang(func(k string) string { return c.env[k] }); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestClean(t *testing.T) {
	cases := []struct {
		in   string
		max  int
		want string
	}{
		{"wifi sürekli kopuyor, bak bakalım", 60, "wifi sürekli kopuyor, bak bakalım"},
		{"  a \n\n\t b  ", 60, "a b"},
		{"İıŞşĞğ", 6, "İıŞşĞğ"},
		{"safe\u202egnp.exe", 60, "safegnp.exe"},
		{"a\u200bb\u2066c", 60, "abc"},
		{"x\x1b[31mred", 60, "x [31mred"},
		{"\xff\xfeok", 60, "�ok"},
		{"\u3164\u2800", 60, ""},
		{strings.Repeat("ş", 30), 10, strings.Repeat("ş", 10) + "…"},
		{"abc def", 4, "abc…"},
	}
	for _, c := range cases {
		if got := Clean(c.in, c.max); got != c.want {
			t.Errorf("Clean(%q, %d) = %q, want %q", c.in, c.max, got, c.want)
		}
	}
}

func TestCodeShowsWhatIsHidden(t *testing.T) {
	if got := Code("rm -rf x\u202e # y\x00", 100); got != `rm -rf x\u202e # y\u0000` {
		t.Errorf("got %q", got)
	}
	if got := Code("a\nb", 100); got != "a\nb" {
		t.Errorf("line breaks must stay: %q", got)
	}
	if got := Code("abcdef", 4); got != "abcd… (+2)" {
		t.Errorf("what is left out must be counted: %q", got)
	}
}

func TestWithT(t *testing.T) {
	got := New("%s kuruldu", "%s was installed").WithT(Same("Firefox"))
	if got.TR != "Firefox kuruldu" || got.EN != "Firefox was installed" {
		t.Errorf("got %+v", got)
	}
	if got.In("tr") != "Firefox kuruldu" || got.In("de") != "Firefox was installed" {
		t.Error("wrong language chosen")
	}
	if (T{TR: "yalnız"}).In("en") != "yalnız" {
		t.Error("a missing translation must fall back to the other language")
	}
}
