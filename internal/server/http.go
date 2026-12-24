package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/Hale-Linux/core/internal/action"
	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/engine"
)

const maxBody = 64 << 10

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
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		code := http.StatusBadRequest
		if big := (*http.MaxBytesError)(nil); errors.As(err, &big) {
			code = http.StatusRequestEntityTooLarge
		}
		refuse(w, code, "the request could not be read: "+err.Error())
		return
	}
	if err := json.Unmarshal(body, req); err != nil {
		refuse(w, http.StatusBadRequest, "the request is not what was expected: "+err.Error())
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
