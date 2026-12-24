package action

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Hale-Linux/core/internal/id"
	"github.com/Hale-Linux/core/internal/text"
)

// Checks for arguments. Every one of them returns the single way a value is
// written, so that the same request always looks the same.

func matches(re *regexp.Regexp, what string) func(string) (string, error) {
	return func(s string) (string, error) {
		if !re.MatchString(s) {
			return "", errors.New("not a valid " + what)
		}
		return s, nil
	}
}

func oneOf(values ...string) func(string) (string, error) {
	return func(s string) (string, error) {
		s = strings.ToLower(s)
		if !slices.Contains(values, s) {
			return "", fmt.Errorf("must be one of %s", strings.Join(values, ", "))
		}
		return s, nil
	}
}

func yesNo(s string) (string, error) {
	switch strings.ToLower(s) {
	case "true", "yes", "on", "1":
		return "true", nil
	case "false", "no", "off", "0":
		return "false", nil
	}
	return "", errors.New("must be true or false")
}

func number(low, high int) func(string) (string, error) {
	return func(s string) (string, error) {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			return "", errors.New("must be a number")
		}
		return strconv.Itoa(min(max(n, low), high)), nil
	}
}

func command(s string) (string, error) {
	if len(s) > 4096 {
		return "", errors.New("longer than 4096 bytes")
	}
	if strings.ContainsRune(s, 0) || !utf8.ValidString(s) {
		return "", errors.New("not plain text")
	}
	return s, nil
}

// whole shows something that will be executed. Nothing of it may be left out on the
// screen: whoever approves it has to be able to read all of it.
func whole(s string) string { return text.Code(s, len(s)) }

// Unit names: no slash, because systemd takes a path as a file to link; no
// backslash, because instances would decode it into a slash; no glob.
var unitName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9:_.@-]*$`)

func unit(s string) (string, error) {
	if len(s) > 200 || !unitName.MatchString(s) || strings.Contains(s, "..") {
		return "", errors.New("not a valid unit name")
	}
	for _, suffix := range []string{".service", ".socket", ".timer", ".path"} {
		if strings.HasSuffix(s, suffix) {
			if len(s) == len(suffix) {
				return "", errors.New("not a valid unit name")
			}
			return s, nil
		}
	}
	for _, suffix := range []string{".target", ".slice", ".scope", ".mount", ".automount", ".swap", ".device"} {
		if strings.HasSuffix(s, suffix) {
			return "", errors.New("only services, sockets, timers and paths can be managed")
		}
	}
	return s + ".service", nil
}

// Flatpak's own rule: at least three parts, a dash only in the last one.
var appID = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)+\.[A-Za-z_][A-Za-z0-9_-]*$`)

func app(s string) (string, error) {
	if len(s) > 255 || !appID.MatchString(s) {
		return "", errors.New("not a valid app id, such as org.mozilla.firefox")
	}
	return s, nil
}

// named checks the name of a thing: letters and digits first, later also what is
// in extra. A regular expression would need megabytes for the letters of all
// languages, for as long as the service runs.
func named(longest int, letter func(rune) bool, extra, what string) func(string) (string, error) {
	return func(s string) (string, error) {
		bad := !utf8.ValidString(s) || utf8.RuneCountInString(s) > longest || s == ""
		for i, r := range s {
			bad = bad || !letter(r) && (i == 0 || !strings.ContainsRune(extra, r))
		}
		if bad {
			return "", errors.New("not a valid " + what)
		}
		return s, nil
	}
}

func ascii(r rune) bool { return r < utf8.RuneSelf && anyLetter(r) }

func anyLetter(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }

var (
	boxName    = named(63, ascii, "_.-", "name")
	zoneName   = named(32, ascii, "_-", "zone")
	outputName = named(32, ascii, "_-", "display name, such as DP-1")
	schemeName = named(64, anyLetter, " ._()+-", "theme name")
	nodeName   = named(128, anyLetter, " ._:()/+-", "sound device")
	modeName   = regexp.MustCompile(`^([1-9]\d{2,4})\s*[xX×]\s*([1-9]\d{2,4})(?:\s*@\s*(\d{2,3}(?:\.\d{1,3})?)\s*(?:[hH][zZ])?)?$`)
)

// displayMode accepts 1920x1080 and 1920x1080@60.
func displayMode(s string) (string, error) {
	m := modeName.FindStringSubmatch(s)
	if m == nil {
		return "", errors.New("must look like 1920x1080@60")
	}
	if m[3] == "" {
		return m[1] + "x" + m[2], nil
	}
	return m[1] + "x" + m[2] + "@" + m[3], nil
}

func scale(s string) (string, error) {
	percent := strings.Contains(s, "%") // 125% in English, %125 in Turkish
	f, err := strconv.ParseFloat(strings.Trim(strings.ReplaceAll(s, ",", "."), " %"), 64)
	if err != nil {
		return "", errors.New("must be a number, such as 1.25")
	}
	if percent || f >= 50 {
		f /= 100
	}
	if !(f >= 0.5 && f <= 4) {
		return "", errors.New("must be between 0.5 and 4")
	}
	return strconv.FormatFloat(f, 'f', -1, 64), nil
}

func vrr(s string) (string, error) {
	switch strings.ToLower(s) {
	case "never", "off", "false", "no", "0":
		return "never", nil
	case "always", "on", "true", "yes", "1":
		return "always", nil
	case "automatic", "auto":
		return "automatic", nil
	}
	return "", errors.New("must be never, always or automatic")
}

// port accepts 8080/tcp, 8080 (tcp) and 6881-6889/udp.
func port(s string) (string, error) {
	numbers, proto, ok := strings.Cut(strings.ToLower(s), "/")
	if !ok {
		proto = "tcp"
	}
	if proto != "tcp" && proto != "udp" {
		return "", errors.New("the protocol must be tcp or udp")
	}
	first, last, isRange := strings.Cut(numbers, "-")
	if !isRange {
		last = first
	}
	a, err1 := strconv.ParseUint(first, 10, 16)
	b, err2 := strconv.ParseUint(last, 10, 16)
	if err1 != nil || err2 != nil || a == 0 || b < a {
		return "", errors.New("must look like 8080/tcp")
	}
	if a == b {
		return fmt.Sprintf("%d/%s", a, proto), nil
	}
	return fmt.Sprintf("%d-%d/%s", a, b, proto), nil
}

// workDir accepts an absolute path or one below the home folder. Whether it may
// be used is decided later, when the person is known.
func workDir(s string) (string, error) {
	if len(s) > 1024 || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f }) || !utf8.ValidString(s) {
		return "", errors.New("not a valid folder")
	}
	if slices.Contains(strings.Split(s, "/"), "..") {
		return "", errors.New("must not go up with two dots")
	}
	return s, nil
}

func label(s string) (string, error) {
	if utf8.RuneCountInString(s) > 60 || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f }) || !utf8.ValidString(s) {
		return "", errors.New("at most 60 characters on one line")
	}
	return s, nil
}

func eventID(s string) (string, error) {
	s = strings.ToUpper(s)
	if !id.Valid(s) {
		return "", errors.New("not a valid id")
	}
	return s, nil
}

// digest is what identifies one version of the system.
var digest = matches(regexp.MustCompile(`^sha256:[0-9a-f]{64}$`), "version digest")

func sorted(names []string) []string {
	slices.Sort(names)
	return names
}
