// Package text holds sentences in both languages of Hale, and the rules for
// showing words that came from somewhere else.
package text

import (
	"fmt"
	"os"
	"strings"
	"unicode"
)

// T is one sentence, written separately in Turkish and in English.
type T struct {
	TR string `json:"tr"`
	EN string `json:"en"`
}

// New returns a sentence in both languages.
func New(tr, en string) T { return T{TR: tr, EN: en} }

// Same returns a sentence that reads the same in both languages, such as a name.
func Same(s string) T { return T{TR: s, EN: s} }

// In returns the sentence in the given language. An unknown language is English.
func (t T) In(lang string) string {
	if (lang == "tr" && t.TR != "") || t.EN == "" {
		return t.TR
	}
	return t.EN
}

// Empty reports whether there is nothing to say.
func (t T) Empty() bool { return t.TR == "" && t.EN == "" }

// With puts values into both sentences, in the manner of fmt.Sprintf. Both must
// use the same number of verbs; indexes such as %[2]s change the order.
func (t T) With(values ...any) T {
	return T{TR: fmt.Sprintf(t.TR, values...), EN: fmt.Sprintf(t.EN, values...)}
}

// WithT is With for values that differ between the languages.
func (t T) WithT(values ...T) T {
	tr, en := make([]any, len(values)), make([]any, len(values))
	for i, v := range values {
		tr[i], en[i] = v.TR, v.EN
	}
	return T{TR: fmt.Sprintf(t.TR, tr...), EN: fmt.Sprintf(t.EN, en...)}
}

// Lang tells which language a session uses: "tr" or "en".
func Lang(getenv func(string) string) string {
	// The order gettext uses. LANGUAGE is a list and only counts when a
	// locale is set at all.
	locale := ""
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if locale = getenv(name); locale != "" {
			break
		}
	}
	if locale == "" || locale == "C" || locale == "POSIX" || strings.HasPrefix(locale, "C.") {
		return "en"
	}
	if list := getenv("LANGUAGE"); list != "" {
		locale, _, _ = strings.Cut(list, ":")
	}
	if locale == "tr" || strings.HasPrefix(locale, "tr_") {
		return "tr"
	}
	return "en"
}

// EnvLang is Lang for the environment of this process.
func EnvLang() string { return Lang(os.Getenv) }

// Clean makes foreign text safe to show on one line: no control characters, no
// characters that change the direction or are invisible, no runs of blanks, and
// not longer than max characters.
func Clean(s string, max int) string {
	var b strings.Builder
	blank := false
	n := 0
	for _, r := range strings.ToValidUTF8(s, "�") {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			blank = b.Len() > 0
			continue
		}
		if hidden(r) {
			continue
		}
		if blank {
			b.WriteByte(' ')
			n++
			blank = false
		}
		if n >= max {
			return strings.TrimRight(b.String(), " ") + "…"
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// Code makes a command or a path safe to show in a box: what cannot be seen is
// written out, and when something had to be left out that is said.
func Code(s string, max int) string {
	var b strings.Builder
	n, left := 0, 0
	for _, r := range s {
		if n >= max {
			left++
			continue
		}
		switch {
		case r == '\n':
			b.WriteRune('\n')
		case r == '\t':
			b.WriteString("    ")
		case r == unicode.ReplacementChar, unicode.IsControl(r), hidden(r), r != ' ' && unicode.IsSpace(r):
			fmt.Fprintf(&b, "\\u%04x", r)
		default:
			b.WriteRune(r)
		}
		n++
	}
	if left > 0 {
		fmt.Fprintf(&b, "… (+%d)", left)
	}
	return b.String()
}

// hidden reports characters nobody can see but that change what is seen:
// direction marks, joiners, tags, private use and unassigned code points.
func hidden(r rune) bool {
	return unicode.In(r, unicode.Cf, unicode.Co, unicode.Cs) || !unicode.IsPrint(r) && !unicode.IsSpace(r) ||
		r == '\u2800' || r == '\u3164' || r == '\uffa0' || r == '\u115f' || r == '\u1160'
}
