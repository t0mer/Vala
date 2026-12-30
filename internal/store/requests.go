package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ErrState means the request was no longer in a state that allows the change.
var ErrState = errors.New("the request is not in that state any more")

// ErrDuplicate means another active request covers the same title.
var ErrDuplicate = errors.New("an active request for this title already exists")

// Request is one person's wish for one title.
type Request struct {
	ID         int64
	Kind       string
	ExternalID int
	Title      string
	Year       int
	Service    string
	// Instance is the arr-mcp id of the service that holds or will hold the
	// title. It is empty until that is known.
	Instance string
	ItemID   string
	// Operation is what approval does: add, seasons or search.
	Operation string
	// Scope tells apart requests for different seasons of one series.
	Scope  string
	Season int
	Label  string
	State  string
	// Step records how far a change in several steps got.
	Step          string
	RequesterChat int64
	RequesterUser int64
	RequesterName string
	ChatTitle     string
	OriginalText  string
	Lang          string
	// Media is the title as JSON.
	Media         string
	DeclineReason string
	ApproverMsg   int
	ApproverPhoto bool
	RequesterMsg  int
	ProgressMsg   int
	ProgressText  string
	ProgressOff   bool
	CreatedAt     time.Time
	UpdatedAt     time.Time
	SubmittedAt   time.Time
	ApprovedAt    time.Time
	ClosedAt      time.Time
	GrabbedAt     time.Time
	CheckedAt     time.Time
	StuckSince    time.Time
	Failures      int
	LastError     string
}

// Where is the arr-mcp id to call for this request.
func (r Request) Where() string {
	if r.Instance != "" {
		return r.Instance
	}
	return r.Service
}

// Notice is a message waiting to be sent. Its key is unique, so one event is
// announced once.
type Notice struct {
	Key      string
	ChatID   int64
	Payload  string
	Attempts int
}

// Event records who did what.
type Event struct {
	UserID int64
	Name   string
	Detail string
}

// Change is what a transition writes besides the request itself.
type Change struct {
	Notices []Notice
	Events  []Event
}

const requestColumns = `id, kind, external_id, title, year, service, item_id, operation, scope, season, label,
	state, step, requester_chat, requester_user, requester_name, chat_title, original_text, lang, media,
	decline_reason, approver_msg, approver_photo, requester_msg, progress_msg, progress_text, progress_off,
	created_at, updated_at, submitted_at, approved_at, closed_at, grabbed_at, checked_at, stuck_since,
	failures, last_error, instance`

func stamp(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func when(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

type scanner interface{ Scan(...any) error }

func scanRequest(row scanner) (Request, error) {
	var r Request
	var created, updated, submitted, approved, closed, grabbed, checked, stuck int64
	err := row.Scan(&r.ID, &r.Kind, &r.ExternalID, &r.Title, &r.Year, &r.Service, &r.ItemID, &r.Operation,
		&r.Scope, &r.Season, &r.Label, &r.State, &r.Step, &r.RequesterChat, &r.RequesterUser, &r.RequesterName,
		&r.ChatTitle, &r.OriginalText, &r.Lang, &r.Media, &r.DeclineReason, &r.ApproverMsg, &r.ApproverPhoto,
		&r.RequesterMsg, &r.ProgressMsg, &r.ProgressText, &r.ProgressOff, &created, &updated, &submitted,
		&approved, &closed, &grabbed, &checked, &stuck, &r.Failures, &r.LastError, &r.Instance)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	r.CreatedAt, r.UpdatedAt, r.SubmittedAt, r.ApprovedAt = when(created), when(updated), when(submitted), when(approved)
	r.ClosedAt, r.GrabbedAt, r.CheckedAt, r.StuckSince = when(closed), when(grabbed), when(checked), when(stuck)
	return r, err
}

func (r Request) values() []any {
	return []any{r.Kind, r.ExternalID, r.Title, r.Year, r.Service, r.ItemID, r.Operation, r.Scope, r.Season,
		r.Label, r.State, r.Step, r.RequesterChat, r.RequesterUser, r.RequesterName, r.ChatTitle,
		r.OriginalText, r.Lang, r.Media, r.DeclineReason, r.ApproverMsg, r.ApproverPhoto, r.RequesterMsg,
		r.ProgressMsg, r.ProgressText, r.ProgressOff, stamp(r.CreatedAt), stamp(r.UpdatedAt),
		stamp(r.SubmittedAt), stamp(r.ApprovedAt), stamp(r.ClosedAt), stamp(r.GrabbedAt), stamp(r.CheckedAt),
		stamp(r.StuckSince), r.Failures, r.LastError, r.Instance}
}

// writable is requestColumns without the id.
var writable = strings.TrimPrefix(requestColumns, "id, ")

// CreateRequest stores a new request and returns it with its id.
func (s *Store) CreateRequest(ctx context.Context, r Request) (Request, error) {
	r.CreatedAt, r.UpdatedAt = s.now(), s.now()
	values := r.values()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO requests (`+writable+`) VALUES (?`+strings.Repeat(", ?", len(values)-1)+`)`, values...) // #nosec G202 -- constant column names and placeholders; values are bound
	if err != nil {
		return r, duplicate(err)
	}
	r.ID, err = res.LastInsertId()
	return r, err
}

func duplicate(err error) error {
	if strings.Contains(err.Error(), "UNIQUE constraint failed: requests.") {
		return ErrDuplicate
	}
	return fmt.Errorf("saving request: %w", err)
}

// Request returns one request.
func (s *Store) Request(ctx context.Context, id int64) (Request, error) {
	return scanRequest(s.db.QueryRowContext(ctx, `SELECT `+requestColumns+` FROM requests WHERE id = ?`, id))
}

// Update changes a request in one transaction, provided it is in one of the
// states in from. change may return notices and events, which are written in
// the same transaction. If change returns an error nothing is written.
func (s *Store) Update(ctx context.Context, id int64, from []string, change func(*Request) (Change, error)) (Request, error) {
	var out Request
	err := s.tx(ctx, func(tx *sql.Tx) error {
		r, err := scanRequest(tx.QueryRowContext(ctx, `SELECT `+requestColumns+` FROM requests WHERE id = ?`, id))
		if err != nil {
			return err
		}
		out = r
		if !slices.Contains(from, r.State) {
			return ErrState
		}
		extra, err := change(&r)
		if err != nil {
			return err
		}
		r.UpdatedAt = s.now()
		values := r.values()
		set := strings.Split(strings.Join(strings.Fields(writable), " "), ", ")
		query := `UPDATE requests SET ` + strings.Join(set, " = ?, ") + ` = ? WHERE id = ?` // #nosec G202 -- constant column names and placeholders; values are bound
		if _, err := tx.ExecContext(ctx, query, append(values, id)...); err != nil {
			return duplicate(err)
		}
		if err := s.enqueue(ctx, tx, extra.Notices); err != nil {
			return err
		}
		for _, e := range extra.Events {
			if _, err := tx.ExecContext(ctx, `INSERT INTO events (at, request_id, user_id, event, detail) VALUES (?, ?, ?, ?, ?)`,
				s.now().Unix(), id, e.UserID, e.Name, e.Detail); err != nil {
				return err
			}
		}
		out = r
		return nil
	})
	return out, err
}

func (s *Store) list(ctx context.Context, where string, args ...any) ([]Request, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+requestColumns+` FROM requests WHERE `+where+` ORDER BY id`, args...) // #nosec G202 -- constant column names and placeholders; values are bound
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Request
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func in(states []string) (string, []any) {
	args := make([]any, len(states))
	for i, s := range states {
		args[i] = s
	}
	return "state IN (?" + strings.Repeat(", ?", len(states)-1) + ")", args
}

// InStates returns the requests in any of the states.
func (s *Store) InStates(ctx context.Context, states ...string) ([]Request, error) {
	where, args := in(states)
	return s.list(ctx, where, args...)
}

// ForChat returns the requests in the states that the chat made or watches.
func (s *Store) ForChat(ctx context.Context, chatID int64, states ...string) ([]Request, error) {
	where, args := in(states)
	where += ` AND (requester_chat = ? OR id IN (SELECT request_id FROM watchers WHERE chat_id = ?))`
	return s.list(ctx, where, append(args, chatID, chatID)...)
}

// ByApproverMessage returns the request whose approver card is the message.
func (s *Store) ByApproverMessage(ctx context.Context, messageID int) (Request, error) {
	return scanRequest(s.db.QueryRowContext(ctx,
		`SELECT `+requestColumns+` FROM requests WHERE approver_msg = ? ORDER BY id DESC LIMIT 1`, messageID))
}

// ActiveFor returns the request in the states for the title and scope.
func (s *Store) ActiveFor(ctx context.Context, service string, externalID int, scope string, states ...string) (Request, error) {
	where, args := in(states)
	where += ` AND service = ? AND external_id = ? AND scope = ?`
	list, err := s.list(ctx, where, append(args, service, externalID, scope)...)
	if err != nil {
		return Request{}, err
	}
	if len(list) == 0 {
		return Request{}, ErrNotFound
	}
	return list[0], nil
}

// ActiveTitle returns the oldest request for a title, whatever its scope.
func (s *Store) ActiveTitle(ctx context.Context, service string, externalID int, states ...string) (Request, error) {
	where, args := in(states)
	where += ` AND service = ? AND external_id = ?`
	list, err := s.list(ctx, where, append(args, service, externalID)...)
	if err != nil {
		return Request{}, err
	}
	if len(list) == 0 {
		return Request{}, ErrNotFound
	}
	return list[0], nil
}

// Watcher is a chat that wants to hear about someone else's request.
type Watcher struct {
	ChatID int64
	Lang   string
}

// AddWatcher adds a chat to a request once.
func (s *Store) AddWatcher(ctx context.Context, requestID int64, w Watcher) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO watchers (request_id, chat_id, lang) VALUES (?, ?, ?)`, requestID, w.ChatID, w.Lang)
	return err
}

// Watchers returns the chats watching a request.
func (s *Store) Watchers(ctx context.Context, requestID int64) ([]Watcher, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT chat_id, lang FROM watchers WHERE request_id = ? ORDER BY chat_id`, requestID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Watcher
	for rows.Next() {
		var w Watcher
		if err := rows.Scan(&w.ChatID, &w.Lang); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

type execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (s *Store) enqueue(ctx context.Context, db execer, notices []Notice) error {
	for _, n := range notices {
		if _, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO outbox (key, chat_id, payload, created_at) VALUES (?, ?, ?, ?)`,
			n.Key, n.ChatID, n.Payload, s.now().Unix()); err != nil {
			return fmt.Errorf("queueing notice: %w", err)
		}
	}
	return nil
}

// Enqueue queues notices outside a transition.
func (s *Store) Enqueue(ctx context.Context, notices ...Notice) error {
	return s.enqueue(ctx, s.db, notices)
}

// Due returns the unsent notices whose time has come, oldest first.
func (s *Store) Due(ctx context.Context, limit int) ([]Notice, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT key, chat_id, payload, attempts FROM outbox WHERE sent_at = 0 AND next_attempt <= ? ORDER BY rowid LIMIT ?`,
		s.now().Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Notice
	for rows.Next() {
		var n Notice
		if err := rows.Scan(&n.Key, &n.ChatID, &n.Payload, &n.Attempts); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// Sent marks a notice as done.
func (s *Store) Sent(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE outbox SET sent_at = ? WHERE key = ?`, s.now().Unix(), key)
	return err
}

// Retry puts a notice off.
func (s *Store) Retry(ctx context.Context, key string, after time.Duration) error {
	_, err := s.db.ExecContext(ctx, `UPDATE outbox SET attempts = attempts + 1, next_attempt = ? WHERE key = ?`,
		s.now().Add(after).Unix(), key)
	return err
}

// Cleanup deletes what is no longer needed: closed requests with their text,
// expired buttons, sent notices and old counters.
func (s *Store) Cleanup(ctx context.Context, keep time.Duration) error {
	cutoff := s.now().Add(-keep).Unix()
	for _, q := range []struct {
		query string
		arg   any
	}{
		{`DELETE FROM events WHERE request_id IN (SELECT id FROM requests WHERE closed_at > 0 AND closed_at < ?)`, cutoff},
		{`DELETE FROM requests WHERE closed_at > 0 AND closed_at < ?`, cutoff},
		{`DELETE FROM actions WHERE expires_at < ?`, s.now().Unix()},
		{`DELETE FROM outbox WHERE sent_at > 0 AND sent_at < ?`, cutoff},
		{`DELETE FROM counters WHERE day < ?`, s.now().Add(-7 * 24 * time.Hour).UTC().Format(time.DateOnly)},
	} {
		if _, err := s.db.ExecContext(ctx, q.query, q.arg); err != nil {
			return fmt.Errorf("cleaning up: %w", err)
		}
	}
	return nil
}

// Count adds one to today's counter and returns the new value.
func (s *Store) Count(ctx context.Context, name string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`INSERT INTO counters (day, name, n) VALUES (?, ?, 1) ON CONFLICT (day, name) DO UPDATE SET n = n + 1 RETURNING n`,
		s.now().UTC().Format(time.DateOnly), name).Scan(&n)
	return n, err
}
