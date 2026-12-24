package session

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Hale-Linux/core/internal/memo"
)

func TestGist(t *testing.T) {
	for in, want := range map[string]string{
		"Kart uyuyormuş.": "Kart uyuyormuş.",
		"## Sonuç\n\nKart **uyuyormuş**, `iwd` tamam.": "Sonuç",
		"\n---\n- [Hale](https://x.y) kuruldu.\n- b":   "Hale kuruldu.",
		"```\nls\n```\n1. Klasör boş.":                 "Klasör boş.",
		"| a | b |\n|---|---|\nTablo bu.":              "Tablo bu.",
		"":                                             "",
		"Bir cümle. İkinci cümle burada duruyor. Üçüncüsü ise artık sığmayacak kadar uzun": "Bir cümle. İkinci cümle burada duruyor.",
		"NetworkManager.service ile ilgili nokta içeren ama hiç bitmeyen uzun bir satır":   "NetworkManager.service ile ilgili nokta içeren…",
	} {
		if got := gist(in, 46); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestQuote(t *testing.T) {
	long := strings.Repeat("ğ", 300)
	if got := quote(long); len([]rune(got)) != 280 || !strings.HasSuffix(got, "ğ…") {
		t.Errorf("%d characters: %.10q", len([]rune(got)), got)
	}
	if got := quote("iki\nsatır  burada"); got != "iki satır burada" {
		t.Errorf("got %q", got)
	}
}

// Sentences of Memo pass, messages of programs do not.
func TestWhy(t *testing.T) {
	for _, s := range []string{
		"This model's usage allowance has run out. You can continue when it refills, or pick another model for now.",
		"The provider could not verify who you are: the API key may be invalid, deleted or expired. Check it under Settings › API Providers.",
		"İstek zaman aşımına uğradı; sağlayıcı zamanında yanıt vermedi. Biraz sonra tekrar dene.",
		"The request timed out — the provider did not answer in time. Try again in a moment.",
		"Konuşma bu modelin bağlam sınırına sığmıyor. Yeni bir sohbet başlat ya da daha geniş bağlamlı bir model seç; Memo normalde bağlam %90'a gelince eski turları kendisi özetler.",
	} {
		for _, raw := range []string{s, "⚠️ " + s, "⏱️ " + s} {
			if got := why(fmt.Errorf("x: %w", &memo.RemoteError{Text: raw}), "tr", "Memo"); got != s {
				t.Errorf("%q became %q", raw, got)
			}
		}
	}
	for _, raw := range []string{"", "x", "⚠️ openai: status 401: Incorrect API key provided.", `Post "https://api.example.org/v1": dial tcp: lookup api.example.org: no such host`,
		"Error calling tool run_command.", "context deadline exceeded", "{\"error\":{\"message\":\"Boom.\"}}", "<html><title>502 Bad Gateway.</title>", "Unexpected EOF."} {
		if got := why(&memo.RemoteError{Text: raw}, "en", "Memo"); got != saidError.EN {
			t.Errorf("%q became %q", raw, got)
		}
	}
	for err, want := range map[error]string{errStopped: "Stopped", errAsleep: saidAsleep.EN, memo.ErrStranger: saidAsleep.EN, memo.ErrSilent: saidSilent.EN,
		&memo.StatusError{Code: 500, Text: "x"}: saidNo.EN, errors.New("unexpected EOF"): saidBroken.EN} {
		if got := why(err, "en", "Claude"); got != want {
			t.Errorf("%v: %q", err, got)
		}
	}
}
