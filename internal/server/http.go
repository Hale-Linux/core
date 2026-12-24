package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/Hale-Linux/core/internal/action"
	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/engine"
)

const (
	maxBody = 64 << 10
	// maxLarge is for the few actions that take a large argument: 256 KB of text and
	// pictures up to 1 MB in all, written as JSON inside of JSON.
	maxLarge = 3 << 20
)

// reading lets only two large requests be read at a time, whoever sends them: haled
// has little memory, and everybody else has to get their answers.
var reading = make(chan struct{}, 2)

// body reads what was sent. Only who says at the beginning that it is large may send more
// than usual, and it still has to be for an action that takes that much.
func body(w http.ResponseWriter, r *http.Request, req any) error {
	limit := int64(maxBody)
	if _, ok := req.(*api.Request); ok && r.ContentLength > maxBody {
		limit = maxLarge
		select {
		case reading <- struct{}{}:
			defer func() { <-reading }()
		case <-r.Context().Done():
			return r.Context().Err()
		}
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		return fmt.Errorf("the request could not be read: %w", err)
	}
	if err := json.Unmarshal(raw, req); err != nil {
		return fmt.Errorf("the request is not what was expected: %w", err)
	}
	if one, ok := req.(*api.Request); ok && len(raw) > maxBody && !action.Large(one.Tool, one.Action) {
		return fmt.Errorf("the request could not be read: %w", &http.MaxBytesError{Limit: maxBody})
	}
	return nil
}

type callerKey struct{}

// ServeRequests answers the assistant and the hale command until l is closed.
func (s *Server) ServeRequests(l net.Listener) error {
	h := &http.Server{
		Handler:           s.routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      s.Engine.Times.Hold + 30*time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if g, ok := c.(*guarded); ok {
				return context.WithValue(ctx, callerKey{}, s.Who(g.uid, g.pid))
			}
			return ctx
		},
	}
	err := h.Serve(s.gate(l, -1))
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, map[string]string{"status": "ok", "service": "haled", "version": s.Version, "mode": string(s.Engine.Mode())})
	})
	mux.HandleFunc("POST /v1/execute", func(w http.ResponseWriter, r *http.Request) {
		var req api.Request
		s.decide(w, r, &req, func(ctx context.Context, by engine.Caller) (api.Answer, error) {
			return s.Engine.Submit(ctx, by.For(req.Assistant), req, engine.Wait{Hold: s.Engine.Times.Hold})
		})
	})
	mux.HandleFunc("POST /v1/rollback", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID        string `json:"snapshot_id"`
			Assistant string `json:"assistant"`
		}
		s.decide(w, r, &req, func(ctx context.Context, by engine.Caller) (api.Answer, error) {
			return s.Engine.Undo(ctx, by.For(req.Assistant), req.ID, engine.Wait{Hold: s.Engine.Times.Hold})
		})
	})
	mux.HandleFunc("POST /v1/mode", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Mode      string `json:"mode"`
			Assistant string `json:"assistant"`
		}
		s.decide(w, r, &req, func(ctx context.Context, by engine.Caller) (api.Answer, error) {
			return s.Engine.SetMode(ctx, by.For(req.Assistant), req.Mode, engine.Wait{Hold: s.Engine.Times.Hold})
		})
	})
	return mux
}

// decide reads a request into req and lets do answer it.
func (s *Server) decide(w http.ResponseWriter, r *http.Request, req any, do func(context.Context, engine.Caller) (api.Answer, error)) {
	by, ok := r.Context().Value(callerKey{}).(engine.Caller)
	if !ok {
		refuse(w, http.StatusForbidden, "it is not known who asks")
		return
	}
	if by.Around {
		refuse(w, http.StatusForbidden, errAround.Error())
		return
	}
	if err := s.Engine.Present(r.Context(), by.UID); err != nil {
		refuse(w, http.StatusForbidden, engine.ErrAway.Error())
		return
	}
	if err := body(w, r, req); err != nil {
		code := http.StatusBadRequest
		if big := (*http.MaxBytesError)(nil); errors.As(err, &big) {
			code = http.StatusRequestEntityTooLarge
		}
		refuse(w, code, err.Error())
		return
	}
	// From here on it may take a while, and that is not the fault of the caller.
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	answer, err := do(r.Context(), by)
	switch {
	case errors.Is(err, action.ErrBadRequest):
		refuse(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, engine.ErrUnknown):
		refuse(w, http.StatusNotFound, err.Error())
	case err != nil:
		s.Log.Error("a request could not be answered", "error", err)
		refuse(w, http.StatusInternalServerError, "something went wrong")
	default:
		reply(w, http.StatusOK, answer)
	}
}

func refuse(w http.ResponseWriter, code int, why string) {
	reply(w, code, map[string]string{"error": why})
}

func reply(w http.ResponseWriter, code int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "something went wrong", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(append(raw, '\n'))
}
