// Package faketg is an in-memory Telegram Bot API for tests.
package faketg

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"
)

// Token is the bot token the fake accepts.
const Token = "1000:fake-token"

// Username is the bot's user name.
const Username = "vala_test_bot"

// BotID is the bot's user id.
const BotID = 1000

// Call is one request made to the API.
type Call struct {
	Method string
	Params map[string]string
	// MessageID is the id given to a sent message.
	MessageID int
}

// Error is a failure to return for a method.
type Error struct {
	Code        int
	Description string
	RetryAfter  int
}

// Server records calls and feeds updates.
type Server struct {
	URL string

	mu      sync.Mutex
	calls   []Call
	updates []*models.Update
	fail    map[string][]Error
	nextUpd int64
	nextMsg int
}

// New starts a fake that stops when the test ends.
func New(t testing.TB) *Server {
	s := &Server{fail: map[string][]Error{}, nextMsg: 100}
	srv := httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(srv.Close)
	s.URL = srv.URL
	return s
}

// Push queues an update for the next getUpdates.
func (s *Server) Push(u *models.Update) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextUpd++
	u.ID = s.nextUpd
	s.updates = append(s.updates, u)
}

// Fail makes the next call of method return e. Repeated calls queue up.
func (s *Server) Fail(method string, e Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail[method] = append(s.fail[method], e)
}

// Calls returns the calls of the given methods, or all but polling.
func (s *Server) Calls(methods ...string) []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Call
	for _, c := range s.calls {
		if len(methods) == 0 {
			if c.Method != "getUpdates" && c.Method != "getMe" {
				out = append(out, c)
			}
			continue
		}
		for _, m := range methods {
			if c.Method == m {
				out = append(out, c)
			}
		}
	}
	return out
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	method, ok := strings.CutPrefix(r.URL.Path, "/bot"+Token+"/")
	if !ok {
		writeError(w, Error{Code: http.StatusUnauthorized, Description: "Unauthorized"})
		return
	}
	params := map[string]string{}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseMultipartForm(1 << 20); err == nil { // #nosec G120 -- the body is bounded above
		for k, v := range r.MultipartForm.Value {
			params[k] = v[0]
		}
	}

	s.mu.Lock()
	call := Call{Method: method, Params: params}
	if strings.HasPrefix(method, "send") && method != "sendChatAction" {
		s.nextMsg++
		call.MessageID = s.nextMsg
	}
	s.calls = append(s.calls, call)
	if q := s.fail[method]; len(q) > 0 {
		s.fail[method] = q[1:]
		s.mu.Unlock()
		writeError(w, q[0])
		return
	}
	s.mu.Unlock()

	switch method {
	case "getMe":
		writeResult(w, models.User{ID: BotID, IsBot: true, FirstName: "Vala", Username: Username})
	case "getUpdates":
		writeResult(w, s.poll(r, params))
	case "getChat":
		id, _ := strconv.ParseInt(params["chat_id"], 10, 64)
		writeResult(w, map[string]any{"id": id, "type": "private"})
	case "answerCallbackQuery", "sendChatAction", "deleteMessage":
		writeResult(w, true)
	default:
		id := call.MessageID
		if id == 0 {
			id, _ = strconv.Atoi(params["message_id"])
		}
		chat, _ := strconv.ParseInt(params["chat_id"], 10, 64)
		writeResult(w, models.Message{ID: id, Chat: models.Chat{ID: chat}})
	}
}

func (s *Server) poll(r *http.Request, params map[string]string) []*models.Update {
	offset, _ := strconv.ParseInt(params["offset"], 10, 64)
	deadline := time.After(50 * time.Millisecond)
	for {
		s.mu.Lock()
		out := []*models.Update{}
		for _, u := range s.updates {
			if u.ID >= offset {
				out = append(out, u)
			}
		}
		s.mu.Unlock()
		if len(out) > 0 {
			return out
		}
		select {
		case <-r.Context().Done():
			return out
		case <-deadline:
			return out
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func writeResult(w http.ResponseWriter, result any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
}

func writeError(w http.ResponseWriter, e Error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.Code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok": false, "error_code": e.Code, "description": e.Description,
		"parameters": map[string]any{"retry_after": e.RetryAfter},
	})
}
