package memo

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
)

// File is a picture that goes along with a question. It is read while it is sent,
// so that a large one is never in memory as a whole.
type File struct {
	Name    string
	Size    int64
	Content io.ReaderAt
}

// ask begins an answer.
func (c *Client) ask(ctx context.Context, chat, message string, pictures []File) (*http.Response, error) {
	if len(pictures) == 0 {
		return c.do(ctx, http.MethodPost, "/api/send/stream", map[string]string{"message": message, "chat_id": chat})
	}
	body, err := form(chat, message, pictures)
	if err != nil {
		return nil, err
	}
	return c.send(ctx, http.MethodPost, "/api/send_file/stream", body)
}

// form is what a browser would send. Every picture is a part with the name "file".
func form(chat, message string, files []File) (*content, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	err := errors.Join(w.WriteField("chat_id", chat), w.WriteField("message", message))
	ends := make([]int, len(files)) // of the text before each file
	size := int64(0)
	for i, f := range files {
		_, e := w.CreateFormFile("file", f.Name)
		err = errors.Join(err, e)
		ends[i] = buf.Len()
		size += f.Size
	}
	if err = errors.Join(err, w.Close()); err != nil {
		return nil, err
	}
	between := buf.Bytes()
	return &content{kind: w.FormDataContentType(), size: size + int64(len(between)), open: func() io.Reader {
		var all []io.Reader
		from := 0
		for i, f := range files {
			all = append(all, bytes.NewReader(between[from:ends[i]]), io.NewSectionReader(f.Content, 0, f.Size))
			from = ends[i]
		}
		return io.MultiReader(append(all, bytes.NewReader(between[from:]))...)
	}}, nil
}

// ErrTooLarge is a picture that is larger than somebody wants to have.
var ErrTooLarge = errors.New("the picture is too large")

// Picture writes a picture of a chat to w. The assistant keeps its pictures
// encrypted, so nobody else can read the file at path.
func (c *Client) Picture(ctx context.Context, path string, w io.Writer, most int64) error {
	resp, err := c.do(ctx, http.MethodGet, "/api/image?path="+url.QueryEscape(path), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// {"data":"data:image/png;base64,…"}
	body := &quoted{r: resp.Body}
	if err := body.skip("base64,", 200); err != nil {
		return err
	}
	n, err := io.Copy(w, io.LimitReader(base64.NewDecoder(base64.StdEncoding, body), most+1))
	switch {
	case err != nil:
		return err
	case n > most:
		return ErrTooLarge
	case !body.ended:
		return io.ErrUnexpectedEOF
	}
	return nil
}

// quoted reads a text of a JSON document up to its closing quote. Base64 has
// nothing in it that JSON would escape, except perhaps a slash, which Go does not.
type quoted struct {
	r     io.Reader
	ended bool
}

func (q *quoted) skip(until string, most int) error {
	var seen []byte
	one := make([]byte, 1)
	for len(seen) < most {
		if _, err := io.ReadFull(q.r, one); err != nil {
			return err
		}
		if seen = append(seen, one[0]); bytes.HasSuffix(seen, []byte(until)) {
			return nil
		}
	}
	return errors.New("this is not a picture")
}

func (q *quoted) Read(p []byte) (int, error) {
	if q.ended {
		return 0, io.EOF
	}
	n, err := q.r.Read(p)
	if i := bytes.IndexByte(p[:n], '"'); i >= 0 {
		q.ended = true
		return i, io.EOF
	}
	return n, err
}
