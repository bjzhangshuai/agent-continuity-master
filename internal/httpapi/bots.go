package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"

	"github.com/agent-continuity/agent-continuity-master/internal/bots"
	"github.com/agent-continuity/agent-continuity-master/internal/operations"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

func WithBots(b *bots.Service) Option { return func(s *Server) { s.bots = b } }
func (s *Server) registerBots(m *http.ServeMux) {
	if s.bots == nil {
		return
	}
	s.bots.Media = func(ctx context.Context, a protocol.Artifact) ([]byte, error) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
		f, temp, e := s.openArtifactContent(req, a)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		if temp {
			defer os.Remove(f.Name())
		}
		return io.ReadAll(io.LimitReader(f, a.Size+1))
	}
	m.HandleFunc("GET /v1/bots/{botID}/webhook", s.botWebhook)
	m.HandleFunc("POST /v1/bots/{botID}/webhook", s.botWebhook)
	for _, method := range []string{"GET", "PUT"} {
		m.HandleFunc(method+" /v1/tasks/{taskID}/bot-studio", s.manageBots)
		m.HandleFunc(method+" /v1/tasks/{taskID}/bot-knowledge", s.botKnowledge)
		m.HandleFunc(method+" /v1/tasks/{taskID}/bots/{botID}/memory", s.botMemory)
	}
	m.HandleFunc("POST /v1/tasks/{taskID}/bots/{botID}/messages", s.submitBot)
	m.HandleFunc("GET /v1/tasks/{taskID}/bot-turns/{turnID}", s.getBot)
}

func botError(w http.ResponseWriter, e error) {
	switch {
	case errors.Is(e, bots.ErrIgnored):
		writeJSON(w, 200, map[string]bool{"ignored": true})
	case errors.Is(e, operations.ErrInvalid):
		writeError(w, 400, "invalid_message", "invalid bot configuration, request or content")
	case errors.Is(e, operations.ErrConflict):
		writeError(w, 409, "message_conflict", "revision, team membership, channel or idempotency conflict")
	default:
		writeStorageError(w, e)
	}
}

func (s *Server) botWebhook(w http.ResponseWriter, r *http.Request) {
	raw, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
	if e != nil {
		writeError(w, 413, "oversize", "message too large")
		return
	}
	reply, e := s.bots.Hook(r.Context(), r.PathValue("botID"), r.Method, r.Header, r.URL.Query(), raw)
	if e != nil {
		botError(w, e)
		return
	}
	if text, ok := reply.(string); ok {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, text)
		return
	}
	writeJSON(w, 200, reply)
}

func (s *Server) submitBot(w http.ResponseWriter, r *http.Request) {
	c, ok := s.authorizeTask(w, r, protocol.PermissionWrite)
	if !ok {
		return
	}
	var in struct {
		Text        string                   `json:"text"`
		Attachments []protocol.BotAttachment `json:"attachments"`
	}
	if !s.decodeJSON(w, r, &in) {
		return
	}
	t, e := s.bots.SubmitMedia(r.Context(), r.PathValue("botID"), c.AccountID, r.PathValue("taskID"), r.Header.Get("Idempotency-Key"), in.Text, in.Attachments)
	if e != nil {
		botError(w, e)
		return
	}
	writeJSON(w, 202, t)
}

func (s *Server) getBot(w http.ResponseWriter, r *http.Request) {
	c, ok := s.authorizeTask(w, r, protocol.PermissionRead)
	if !ok {
		return
	}
	t, e := s.bots.Get(r.Context(), c.AccountID, r.PathValue("taskID"), r.PathValue("turnID"))
	if e != nil {
		botError(w, e)
		return
	}
	writeJSON(w, 200, t)
}

func (s *Server) botOwner(w http.ResponseWriter, r *http.Request) (protocol.Task, bool) {
	c, ok := s.authorizeTask(w, r, protocol.PermissionWrite)
	if !ok {
		return protocol.Task{}, false
	}
	t, e := s.store.GetTask(r.Context(), r.PathValue("taskID"))
	if e != nil {
		writeStorageError(w, e)
		return t, false
	}
	if t.AccountID != c.AccountID {
		writeError(w, 403, "owner_only", "task owner required")
		return t, false
	}
	if t.OrganizationID != "" {
		role := s.tenantRole(r, c, t.OrganizationID)
		if role != "owner" && role != "admin" {
			writeError(w, 403, "bot_admin_required", "tenant bot administration required")
			return t, false
		}
	}
	return t, true
}
func (s *Server) manageBots(w http.ResponseWriter, r *http.Request) {
	t, ok := s.botOwner(w, r)
	if !ok {
		return
	}
	if r.Method == "PUT" {
		var change bots.Edit
		if !s.decodeJSON(w, r, &change) {
			return
		}
		if e := s.bots.Edit(r.Context(), t, change); e != nil {
			botError(w, e)
			return
		}
	}
	result, e := s.bots.Studio(r.Context(), t)
	if e != nil {
		botError(w, e)
		return
	}
	writeJSON(w, 200, result)
}
func (s *Server) botKnowledge(w http.ResponseWriter, r *http.Request) {
	t, ok := s.botOwner(w, r)
	if !ok {
		return
	}
	var in *bots.Library
	if r.Method == "PUT" {
		in = &bots.Library{}
		if !s.decodeJSON(w, r, in) {
			return
		}
	}
	lib, e := s.bots.Library(r.Context(), t, in)
	if e != nil {
		botError(w, e)
		return
	}
	if q := r.URL.Query().Get("q"); q != "" {
		if len(q) > 8192 {
			botError(w, operations.ErrInvalid)
			return
		}
		writeJSON(w, 200, map[string]any{"hits": lib.Search(q, 5)})
		return
	}
	writeJSON(w, 200, lib)
}
func (s *Server) botMemory(w http.ResponseWriter, r *http.Request) {
	t, ok := s.botOwner(w, r)
	if !ok {
		return
	}
	var in *bots.Memory
	if r.Method == "PUT" {
		in = &bots.Memory{}
		if !s.decodeJSON(w, r, in) {
			return
		}
	}
	m, e := s.bots.Memory(r.Context(), t, r.PathValue("botID"), operations.ID("sender", t.ID, t.AccountID), in)
	if e != nil {
		botError(w, e)
		return
	}
	writeJSON(w, 200, m)
}

func (s *Server) botHistory(r *http.Request, task string) ([]protocol.BotTurn, error) {
	return bots.History(r.Context(), s.store, task, "", "", 0)
}
