// Package store is the hub's view of the SQLite database the web app owns (protocol/schema.sql).
package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct{ DB *sql.DB }

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)")
	if err != nil {
		return nil, err
	}
	return &Store{DB: db}, nil
}

// CheckSchema fails until the web app has created the tables the hub needs.
func (s *Store) CheckSchema(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `SELECT id, organization_id, name, token_hash, created_at, last_seen_at FROM agents LIMIT 0`)
	if err != nil {
		return fmt.Errorf("the database has no agents table yet (start the web app first): %w", err)
	}
	return nil
}

type Agent struct{ ID, OrgID, Name string }

// TokenHash is what agents.token_hash holds for a token.
func TokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *Store) AgentByToken(ctx context.Context, token string) (Agent, error) {
	var a Agent
	err := s.DB.QueryRowContext(ctx, `SELECT id, organization_id, name FROM agents WHERE token_hash = ?`, TokenHash(token)).
		Scan(&a.ID, &a.OrgID, &a.Name)
	return a, err
}

// TouchAgent records that the agent is connected; false means it was deleted.
func (s *Store) TouchAgent(ctx context.Context, id string, now time.Time) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE agents SET last_seen_at = ? WHERE id = ?`, now.UnixMilli(), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
