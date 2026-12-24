package session

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/memo"
	"github.com/Hale-Linux/core/internal/text"
	"github.com/Hale-Linux/core/internal/words"
)

// quoteLength is how much of a request haled keeps as its reason, and Memo sends.
const quoteLength = 280

// quote is a request the way it comes back as the reason of an event of haled.
func quote(ask string) string {
	if r := []rune(ask); len(r) > quoteLength {
		ask = string(r[:quoteLength-1]) + "…"
	}
	return text.Clean(ask, quoteLength)
}

var (
	linked = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	marks  = strings.NewReplacer("**", "", "__", "", "`", "", "~~", "")
	bullet = regexp.MustCompile(`^\s*(#{1,6}|[-*+•]|\d+[.)]|>)\s+`)
)

// gist is the beginning of an answer as plain text, short enough for one line of
// the flow: whole sentences as far as they fit.
func gist(answer string, max int) string {
	code := false
	var line string
	for l := range strings.Lines(answer) {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "```") {
			code = !code
			continue
		}
		if l = plainLine(l); !code && l != "" && !strings.HasPrefix(l, "|") && strings.Trim(l, "-*_= ") != "" {
			line = l
			break
		}
	}
	line = text.Clean(line, 2000)
	if utf8.RuneCountInString(line) <= max {
		return line
	}
	// The last end of a sentence that fits.
	end, n := 0, 0
	runes := []rune(line)
	for i, r := range runes {
		if n++; n > max {
			break
		}
		if strings.ContainsRune(".!?…", r) && i+2 < len(runes) && runes[i+1] == ' ' && (unicode.IsUpper(runes[i+2]) || unicode.IsDigit(runes[i+2])) {
			end = i + 1
		}
	}
	if end > 0 {
		return string(runes[:end])
	}
	return text.Clean(line, max)
}

func plainLine(l string) string {
	return strings.TrimSpace(marks.Replace(linked.ReplaceAllString(bullet.ReplaceAllString(l, ""), "$1")))
}

// errStopped means that the person has stopped the request.
var errStopped = errors.New("stopped by the person")

var (
	saidAsleep = text.New("Memo başlatılamadı, isteğin iletilmedi. Birazdan yeniden dene; yine olmazsa bilgisayarı yeniden başlat.",
		"Memo could not be started, so your request did not reach it. Try again in a moment; if that does not help, restart the computer.")
	saidSilent = text.New("Memo yarıda sustu, yanıt gelmedi. Yeniden dene.", "Memo went silent halfway and there is no answer. Try again.")
	saidBroken = text.New("Memo yarıda kapandı, yanıt gelmedi. Yeniden dene.", "Memo stopped halfway and there is no answer. Try again.")
	saidNo     = text.New("Memo isteğini almadı. Birazdan yeniden dene.", "Memo did not take your request. Try again in a moment.")
	saidGone   = text.New("Bu sohbet artık yok, isteğin iletilmedi. Yeni bir sohbette yeniden sor.", "This chat is gone, so your request was not sent. Ask again in a new chat.")
	saidSignIn = text.New("%[1]s için oturum açman gerekiyor, isteğin iletilmedi. Memo’nun penceresinde oturum aç ya da başka bir yardımcı seç.",
		"You need to sign in to %[1]s, so your request was not sent. Sign in in Memo’s window or choose another assistant.")
	saidMissing = text.New("%[1]s bu bilgisayarda kurulu değil, isteğin iletilmedi. Memo’nun penceresinden kur ya da başka bir yardımcı seç.",
		"%[1]s is not installed on this computer, so your request was not sent. Install it in Memo’s window or choose another assistant.")
	saidAway = text.New("%[1]s bu bilgisayarda Memo’nun sohbetlerinde kullanılamıyor, isteğin iletilmedi. Başka bir yardımcı seç.",
		"%[1]s cannot be used in Memo’s chats on this computer, so your request was not sent. Choose another assistant.")
	saidOther = text.New("Yanıt gelmedi, %[1]s hata verdi. Birazdan yeniden dene ya da başka bir yardımcı seç.",
		"There is no answer because %[1]s reported an error. Try again in a moment or choose another assistant.")
	saidError = text.New("Yanıt gelmedi, Memo’nun kullandığı model hata verdi. Birazdan yeniden dene ya da Memo’da başka bir model seç.",
		"There is no answer because the model Memo uses reported an error. Try again in a moment or choose another model in Memo.")
)

// why says to a person why there is no answer, in the language of the session. name
// is who should have answered.
func why(err error, lang, name string) string {
	var no *unusable
	var remote *memo.RemoteError
	var status *memo.StatusError
	switch {
	case errors.Is(err, errStopped):
		return words.Cancelled.In(lang)
	case errors.As(err, &no) && no.said != "": // Memo knows best what is wrong
		return no.said
	case errors.As(err, &no) && no.state == away:
		return saidAway.With(no.name).In(lang)
	case errors.As(err, &no) && no.state == api.AssistantMissing:
		return saidMissing.With(no.name).In(lang)
	case errors.As(err, &no):
		return saidSignIn.With(no.name).In(lang)
	case errors.Is(err, errAsleep), errors.Is(err, memo.ErrStranger):
		return saidAsleep.In(lang)
	case errors.Is(err, memo.ErrNoChat):
		return saidGone.In(lang)
	case errors.Is(err, memo.ErrSilent):
		return saidSilent.In(lang)
	case errors.As(err, &remote):
		if s := sentence(remote.Text); s != "" {
			return s
		}
		if name != "" && name != "Memo" {
			return saidOther.With(name).In(lang)
		}
		return saidError.In(lang)
	case errors.As(err, &status):
		return saidNo.In(lang)
	}
	return saidBroken.In(lang)
}

var statusTag = regexp.MustCompile(`\s*\(HTTP \d+\)`)

// sentence returns what the assistant said about an error if it is meant for
// people. Memo has sentences for what usually goes wrong; the rest are messages
// of programs, and those say nothing to anybody.
func sentence(raw string) string {
	s := strings.TrimLeftFunc(raw, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	s = text.Clean(statusTag.ReplaceAllString(s, ""), 400)
	first, _ := utf8.DecodeRuneInString(s)
	last, _ := utf8.DecodeLastRuneInString(s)
	lower := strings.ToLower(s)
	for _, sign := range []string{"{", "}", "[", "]", "<", ">", "://", "\\", "=", "_", "status ", "error:", "dial ", ": lookup", "eof", "panic"} {
		if strings.Contains(lower, sign) {
			return ""
		}
	}
	if !unicode.IsUpper(first) || !strings.ContainsRune(".!?…", last) || !strings.Contains(s, " ") {
		return ""
	}
	return s
}
