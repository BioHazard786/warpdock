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

	"github.com/BioHazard786/warpdock/engine/internal/proto"
)

type Store struct{ DB *sql.DB }

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)")
	if err != nil {
		return nil, err
	}
	return &Store{DB: db}, nil
}

// hubColumns is what the hub reads and writes of each table (protocol/schema.sql). A database the
// web app has not migrated yet, or has migrated differently, fails at start naming the table.
var hubColumns = []struct{ table, columns string }{
	{"agents", "id, organization_id, name, token_hash, created_at, last_seen_at"},
	{"channels", "id, organization_id, name, type, config, secret, created_at"},
	{"events", "id, organization_id, agent_id, kind, stack, container, deploy, text, created_at"},
	{"hooks", "id, organization_id, agent_id, stack, mode, secret, created_at, last_used_at"},
}

// CheckSchema fails until the web app has created the tables and columns the hub needs.
func (s *Store) CheckSchema(ctx context.Context) error {
	for _, t := range hubColumns {
		if _, err := s.DB.ExecContext(ctx, "SELECT "+t.columns+" FROM "+t.table+" LIMIT 0"); err != nil {
			return fmt.Errorf("the database is not ready for this hub: table %s (start the web app of the same release first, so it migrates): %w", t.table, err)
		}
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

// AgentExists reports whether the agent has not been removed in the dashboard.
func (s *Store) AgentExists(ctx context.Context, id string) bool {
	var one int
	return s.DB.QueryRowContext(ctx, `SELECT 1 FROM agents WHERE id = ?`, id).Scan(&one) == nil
}

func orNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// AddEvent stores an event of the agent once; false when it is already there (sent again).
func (s *Store) AddEvent(ctx context.Context, a Agent, e proto.Event) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `INSERT OR IGNORE INTO events (id, organization_id, agent_id, kind, stack, container, deploy, text, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, a.ID+"/"+e.ID, a.OrgID, a.ID, e.Kind, orNull(e.Stack), orNull(e.Container), orNull(e.Deploy), e.Text, e.At.UnixMilli())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

type Channel struct {
	ID, Name, Type string
	Config         []byte
	Secret         string
}

const channelColumns = `id, name, type, config, coalesce(secret, '')`

func scanChannel(row interface{ Scan(...any) error }) (Channel, error) {
	var c Channel
	err := row.Scan(&c.ID, &c.Name, &c.Type, &c.Config, &c.Secret)
	return c, err
}

// Channels lists where a workspace's alerts go.
func (s *Store) Channels(ctx context.Context, org string) ([]Channel, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+channelColumns+` FROM channels WHERE organization_id = ? ORDER BY name`, org)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Channel
	for rows.Next() {
		c, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) Channel(ctx context.Context, id string) (Channel, error) {
	return scanChannel(s.DB.QueryRowContext(ctx, `SELECT `+channelColumns+` FROM channels WHERE id = ?`, id))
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

type Hook struct{ ID, AgentID, Stack, Mode, Secret string }

func (s *Store) Hook(ctx context.Context, id string) (Hook, error) {
	h := Hook{ID: id}
	err := s.DB.QueryRowContext(ctx, `SELECT agent_id, stack, mode, secret FROM hooks WHERE id = ?`, id).
		Scan(&h.AgentID, &h.Stack, &h.Mode, &h.Secret)
	return h, err
}

func (s *Store) TouchHook(ctx context.Context, id string, now time.Time) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE hooks SET last_used_at = ? WHERE id = ?`, now.UnixMilli(), id)
	return err
}
