// Package memo talks to the assistant: over HTTP on this computer, as described
// in the README of memo-package.
package memo

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxAddress = 200
	keyLength  = 64      // hexadecimal digits
	maxLine    = 4 << 20 // one event; an answer comes in one piece at the end
	maxReply   = 1 << 20
)

// Address reads where the assistant answers. The file is there while it does.
func Address(file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxAddress))
	if err != nil {
		return "", err
	}
	u, err := url.Parse(strings.TrimSpace(string(raw)))
	if err != nil || u.Scheme != "http" || u.User != nil || strings.Trim(u.Path, "/") != "" {
		return "", errors.New("the address of the assistant makes no sense")
	}
	at, err := netip.ParseAddrPort(u.Host)
	if err != nil || !at.Addr().IsLoopback() || at.Port() == 0 {
		return "", errors.New("the assistant is not on this computer")
	}
	return "http://" + at.String(), nil
}

// KeyFile is where the key to the assistant lies: next to its address.
func KeyFile(address string) string { return filepath.Join(filepath.Dir(address), "token") }

// key reads the key. The assistant makes a new one whenever it starts; one from
// before there were keys has none and does not ask for it either.
func key(file string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxAddress))
	k := strings.TrimSpace(string(raw))
	if _, bad := hex.DecodeString(k); err != nil || bad != nil || len(k) != keyLength {
		return ""
	}
	return k
}

// Client calls the assistant at one address.
type Client struct {
	base    string
	keyFile string
	http    *http.Client
}

// New returns a client. It keeps no idle connections, so that it costs nothing
// while nothing happens.
func New(base, keyFile string) *Client {
	return &Client{base: base, keyFile: keyFile, http: &http.Client{
		Transport:     &http.Transport{DialContext: dial, DisableKeepAlives: true, DisableCompression: true, ResponseHeaderTimeout: silence},
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("the assistant does not redirect") },
	}}
}

// StatusError is an answer that says no.
type StatusError struct {
	Code int
	Text string
}

func (e *StatusError) Error() string { return fmt.Sprintf("the assistant says %d: %s", e.Code, e.Text) }

// content is what a request carries. It can be read more than once.
type content struct {
	kind string
	size int64
	open func() io.Reader
}

func (c *Client) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	if body == nil {
		return c.send(ctx, method, path, nil)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return c.send(ctx, method, path, &content{kind: "application/json", size: int64(len(raw)), open: func() io.Reader { return bytes.NewReader(raw) }})
}

func (c *Client) send(ctx context.Context, method, path string, body *content) (*http.Response, error) {
	k := key(c.keyFile)
	resp, err := c.once(ctx, method, path, body, k)
	var no *StatusError
	if errors.As(err, &no) && no.Code == http.StatusUnauthorized {
		// It may have started anew between the two: then there is another key.
		if newer := key(c.keyFile); newer != k {
			return c.once(ctx, method, path, body, newer)
		}
	}
	return resp, err
}

func (c *Client) once(ctx context.Context, method, path string, body *content, key string) (*http.Response, error) {
	var data io.Reader
	if body != nil {
		data = body.open()
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, data)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = body.size
		req.Header.Set("Content-Type", body.kind)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		said, _ := io.ReadAll(io.LimitReader(resp.Body, 2000))
		return nil, &StatusError{Code: resp.StatusCode, Text: strings.TrimSpace(string(said))}
	}
	return resp, nil
}

// call sends a small request with a small answer.
func (c *Client) call(ctx context.Context, path string, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := c.do(ctx, http.MethodPost, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReply))
	if err != nil || out == nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// Activity is what the assistant is doing, whoever asked for it.
type Activity struct {
	State  string `json:"state"`
	Tool   string `json:"tool_name"`
	Action string `json:"action"`
}

// Follow reports what the assistant does, first how it is now, until ctx or the
// assistant ends.
func (c *Client) Follow(ctx context.Context, heard func(Activity)) error {
	resp, err := c.do(ctx, http.MethodGet, "/api/mascot/activity?stream=1", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return events(resp.Body, func(raw []byte) error {
		var a Activity
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		heard(a)
		return nil
	})
}

// NewChat opens a chat for one question. The window keeps showing what it shows.
func (c *Client) NewChat(ctx context.Context) (string, error) {
	var chat struct {
		ID string `json:"id"`
	}
	if err := c.call(ctx, "/api/chats/new", map[string]bool{"activate": false}, &chat); err != nil {
		return "", err
	}
	if chat.ID == "" {
		return "", errors.New("the assistant opened no chat")
	}
	return chat.ID, nil
}

// Stop ends the work in a chat. Not listening any longer does not end it.
func (c *Client) Stop(ctx context.Context, chat string) error {
	return c.call(ctx, "/api/chats/stop", map[string]string{"chat_id": chat}, nil)
}

// Permit answers a question that the assistant asks itself.
func (c *Client) Permit(ctx context.Context, request string, allow bool) error {
	policy := map[bool]string{true: "allow_once", false: "deny_once"}[allow]
	return c.call(ctx, "/api/agent/permission", map[string]string{"request_id": request, "policy": policy}, nil)
}

// errEnd stops reading a stream that has said everything.
var errEnd = errors.New("end")

// events reads server-sent events: the data of each, joined from its lines.
func events(r io.Reader, hear func([]byte) error) error {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 0, 4096), maxLine)
	var data []byte
	for s.Scan() {
		line := s.Bytes()
		if len(line) == 0 {
			if len(data) > 0 {
				if err := hear(data); err != nil {
					return err
				}
			}
			data = data[:0]
			continue
		}
		if value, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			if len(data) > 0 {
				data = append(data, '\n')
			}
			if data = append(data, bytes.TrimPrefix(value, []byte(" "))...); len(data) > maxLine {
				return bufio.ErrTooLong
			}
		}
	}
	if err := s.Err(); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}
