package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestAgents(t *testing.T) {
	s := Test(t)
	ctx := context.Background()
	if err := s.CheckSchema(ctx); err != nil {
		t.Fatal(err)
	}
	a := s.AddAgent(t, "org1", "web-1", "wda_secret")
	got, err := s.AgentByToken(ctx, "wda_secret")
	if err != nil || got.ID != a.ID || got.OrgID != "org1" || got.Name != "web-1" {
		t.Fatalf("got %+v %v", got, err)
	}
	if _, err := s.AgentByToken(ctx, "wda_other"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("unknown token: %v", err)
	}
	if ok, err := s.TouchAgent(ctx, a.ID, time.UnixMilli(42)); !ok || err != nil {
		t.Fatalf("touch: %v %v", ok, err)
	}
	var seen int64
	s.DB.QueryRow(`SELECT last_seen_at FROM agents WHERE id = ?`, a.ID).Scan(&seen)
	if seen != 42 {
		t.Errorf("last_seen_at %d", seen)
	}
	s.DB.Exec(`DELETE FROM agents WHERE id = ?`, a.ID)
	if ok, _ := s.TouchAgent(ctx, a.ID, time.Now()); ok {
		t.Error("a deleted agent still counts")
	}
}

func TestCheckSchema(t *testing.T) {
	s, err := Open(t.TempDir() + "/empty.db")
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	if err := s.CheckSchema(context.Background()); err == nil {
		t.Error("an empty database passed")
	}
}

func TestCheckSchemaNamesTheMissingTable(t *testing.T) {
	s := Test(t) // protocol/schema.sql applied
	if err := s.CheckSchema(context.Background()); err != nil {
		t.Fatalf("a complete schema failed: %v", err)
	}
	if _, err := s.DB.Exec("ALTER TABLE hooks DROP COLUMN last_used_at"); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckSchema(context.Background()); err == nil || !strings.Contains(err.Error(), "table hooks") {
		t.Errorf("a missing column passed or was not named: %v", err)
	}
}
