// Package fakeclaude is a stand-in for the Messages API in tests.
package fakeclaude

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// Server answers every request with Answer as the model's text.
type Server struct {
	URL string

	mu sync.Mutex
	// Answer is the text of the reply.
	Answer string
	// StopReason is "end_turn" unless set.
	StopReason string
	// Status, when set, fails the request with that HTTP status.
	Status   int
	requests []map[string]any
}

// New starts a Server.
func New(t *testing.T) *Server {
	s := &Server{}
	srv := httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(srv.Close)
	s.URL = srv.URL
	return s
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, body)
	w.Header().Set("Content-Type", "application/json")
	if s.Status != 0 {
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(s.Status)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"api_error","message":"unavailable"}}`))
		return
	}
	stop := s.StopReason
	if stop == "" {
		stop = "end_turn"
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": "msg_test", "type": "message", "role": "assistant", "model": body["model"],
		"content":     []map[string]any{{"type": "text", "text": s.Answer}},
		"stop_reason": stop, "usage": map[string]any{"input_tokens": 1, "output_tokens": 1},
	})
}

// Set changes how the server answers.
func (s *Server) Set(change func(*Server)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(s)
}

// Requests returns the bodies received so far.
func (s *Server) Requests() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.requests...)
}

// Say is the JSON of an answer; fields left out are null.
func Say(fields map[string]any) string {
	full := map[string]any{"intent": "request", "kind": "unknown", "title": nil, "original_text_title": nil,
		"year": nil, "season_scope": "unspecified", "season": nil, "language": "en"}
	for k, v := range fields {
		full[k] = v
	}
	out, _ := json.Marshal(full)
	return string(out)
}
