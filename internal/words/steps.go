package words

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Hale-Linux/core/internal/text"
)

// What the approval screen answers to "Can it be undone?" when there is nothing to undo.
var NoUndoNeeded = text.New("Gerek yok, hiçbir ayar değişmiyor.", "Not needed, no setting changes.")

// CanUndo says the same where nobody asked the question: as a sentence of its own,
// or not at all when there is nothing to undo. answer is what the approval screen says.
func CanUndo(possible bool, answer text.T) text.T {
	switch {
	case possible:
		return text.New("Sonradan geri alınabilir.", "It can be undone later.")
	case answer.Empty() || answer == NoUndoNeeded:
		return text.T{}
	}
	return text.New("Geri alınamaz.", "It cannot be undone.")
}

// named are the phrases for something that happens to a service whose name is known.
// The name stands in the accusative in Turkish.
var named = map[string]Phrase{
	"start":   p("%s başlatıyor", "%s başlattı", "Starting %s", "Started %s"),
	"stop":    p("%s durduruyor", "%s durdurdu", "Stopping %s", "Stopped %s"),
	"restart": p("%s yeniden başlatıyor", "%s yeniden başlattı", "Restarting %s", "Restarted %s"),
	"enable":  p("%s açılışa ekliyor", "%s açılışa ekledi", "Turning on %s", "Turned on %s"),
	"disable": p("%s açılıştan çıkarıyor", "%s açılıştan çıkardı", "Turning off %s", "Turned off %s"),
}

// Step is For with the thing it is about, when the request names one that people know.
func Step(tool, action, args string) Phrase {
	general := For(tool, action)
	ph, ok := named[action]
	if !ok || tool != "sys_systemd_manage" {
		return general
	}
	var values struct {
		Unit string `json:"unit"`
	}
	if json.Unmarshal([]byte(args), &values) != nil || !HasName(strings.TrimSpace(values.Unit)) {
		return general
	}
	name := Service(strings.TrimSpace(values.Unit))
	object := text.New(accusative(name), inSentence(name))
	return Phrase{Doing: ph.Doing.WithT(object), Did: ph.Did.WithT(object)}
}

// inSentence is an English name in the middle of a sentence. Names that are the same
// in both languages, and ours, are proper names.
func inSentence(name text.T) string {
	if name.TR == name.EN || strings.HasPrefix(name.EN, "Hale") {
		return name.EN
	}
	first, size := utf8.DecodeRuneInString(name.EN)
	return string(unicode.ToLower(first)) + name.EN[size:]
}

// spoken has the vowel that the end of a foreign name is said with, where the
// letters do not tell.
var spoken = map[string]string{"Docker": "’ı", "Wi-Fi": "’yi", "Tailscale": "’i", "Thunderbolt": "’u"}

// accusative is a name of the table as the object of a Turkish sentence:
// "Bluetooth’u", "Ağ bağlantısını", "Yazdırmayı", "Uzaktan erişimi (SSH)".
func accusative(name text.T) string {
	if name.TR == name.EN {
		if end, ok := spoken[name.TR]; ok {
			return name.TR + end
		}
		return name.TR + "’" + suffix(name.TR, "y")
	}
	word, note, _ := strings.Cut(name.TR, " (")
	link := "y"
	if owned(word) {
		link = "n"
	}
	word += suffix(word, link)
	if note != "" {
		word += " (" + note
	}
	return word
}

const vowels = "aıoueiöü"

// suffix is the ending that agrees with the last vowel. link stands between two vowels.
func suffix(word, link string) string {
	end := "i"
	runes := []rune(strings.ToLowerSpecial(unicode.TurkishCase, word))
	for _, r := range runes {
		switch r {
		case 'a', 'ı':
			end = "ı"
		case 'o', 'u':
			end = "u"
		case 'e', 'i':
			end = "i"
		case 'ö', 'ü':
			end = "ü"
		}
	}
	if strings.ContainsRune(vowels, runes[len(runes)-1]) {
		return link + end
	}
	return end
}

// owned reports whether a name is a compound such as "giriş ekranı", which already ends
// in the suffix of the owner. All others of the table that end in a vowel are listed.
func owned(name string) bool {
	last, _ := utf8.DecodeLastRuneInString(name)
	if !strings.ContainsRune("ıiuü", last) {
		return false
	}
	return !strings.HasSuffix(name, "kurucu")
}
