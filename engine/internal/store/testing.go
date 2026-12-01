package store

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// Test opens a fresh database with protocol/schema.sql applied.
// shortcut: apply web/drizzle/*.sql instead once the web app exists, as warppulse does.
func Test(t testing.TB) *Store {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	ddl, err := os.ReadFile(filepath.Join(filepath.Dir(here), "..", "..", "..", "protocol", "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(filepath.Join(t.TempDir(), "warpdock.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.DB.Close() })
	if _, err := s.DB.Exec(string(ddl)); err != nil {
		t.Fatal(err)
	}
	return s
}

// AddAgent inserts an agent the way the web app does.
func (s *Store) AddAgent(t testing.TB, org, name, token string) Agent {
	t.Helper()
	a := Agent{ID: "agent-" + name, OrgID: org, Name: name}
	if _, err := s.DB.Exec(`INSERT INTO agents (id, organization_id, name, token_hash, created_at) VALUES (?, ?, ?, ?, ?)`,
		a.ID, org, name, TokenHash(token), time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	return a
}
