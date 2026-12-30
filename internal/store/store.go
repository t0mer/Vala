// Package store keeps Vala's state in one SQLite file.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	// The pure Go driver keeps CGO off.
	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

// ErrNotFound means there is no such row, or it has expired.
var ErrNotFound = errors.New("not found")

// Store is the database.
type Store struct {
	db *sql.DB
	// clock can be replaced while the bot runs, in tests.
	clock atomic.Pointer[func() time.Time]
}

func (s *Store) now() time.Time { return (*s.clock.Load())() }

// Open opens or creates the database in dir and applies the migrations.
func Open(ctx context.Context, dir string) (*Store, error) {
	path := filepath.Join(dir, "vala.db")
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_txlock=immediate")
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}
	// One connection serialises writers, which is plenty for one bot.
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	s.SetClock(time.Now)
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// SetClock replaces the clock in tests.
func (s *Store) SetClock(now func() time.Time) { s.clock.Store(&now) }

// Now is the store's clock.
func (s *Store) Now() time.Time { return s.now() }

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS migrations (name TEXT PRIMARY KEY)`); err != nil {
		return fmt.Errorf("preparing migrations: %w", err)
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	slices.Sort(names)
	for _, name := range names {
		err := s.tx(ctx, func(tx *sql.Tx) error {
			var done int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM migrations WHERE name = ?`, name).Scan(&done); err != nil || done > 0 {
				return err
			}
			script, err := migrations.ReadFile(name)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, string(script)); err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO migrations (name) VALUES (?)`, name)
			return err
		})
		if err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
	}
	return nil
}

func (s *Store) tx(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Action is what a button does. Telegram holds only its random id.
type Action struct {
	ID        string
	RequestID int64
	Action    string
	Value     string
	// UserID is the only user who may press the button.
	UserID  int64
	Expires time.Time
}

// SaveAction stores a button action and returns its id.
func (s *Store) SaveAction(ctx context.Context, a Action) (string, error) {
	raw := make([]byte, 12)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	id := hex.EncodeToString(raw)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO actions (id, request_id, action, value, user_id, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, a.RequestID, a.Action, a.Value, a.UserID, a.Expires.Unix())
	if err != nil {
		return "", fmt.Errorf("saving action: %w", err)
	}
	return id, nil
}

// Action returns an action that has not expired.
func (s *Store) Action(ctx context.Context, id string) (Action, error) {
	a := Action{ID: id}
	var expires int64
	err := s.db.QueryRowContext(ctx,
		`SELECT request_id, action, value, user_id, expires_at FROM actions WHERE id = ? AND expires_at > ?`,
		id, s.now().Unix()).Scan(&a.RequestID, &a.Action, &a.Value, &a.UserID, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	a.Expires = time.Unix(expires, 0)
	return a, err
}
