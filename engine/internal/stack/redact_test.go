package stack

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Every value an env or secret file holds, now or in history.
var testSecrets = []string{"hunter2secret", "s3cr3tpass", "tok-abcdef", "multi-line-one", "multi-line-two", "filepw-123456", "oldpassword1"}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

const secretCompose = `services:
  web:
    image: nginx
    env_file: [secrets.txt]
    environment:
      FOO: ${PASSWORD}
secrets:
  db:
    file: ./db_password.txt
`

func secretStack(t *testing.T) *Manager {
	t.Helper()
	m := &Manager{StacksDir: t.TempDir(), DataDir: t.TempDir(), Self: "warpdock"}
	dir := filepath.Join(m.StacksDir, "app")
	put(t, filepath.Join(dir, "compose.yaml"), secretCompose)
	put(t, filepath.Join(dir, ".env"), "# PASSWORD=commented-out\nPASSWORD=hunter2secret\nPORT=80\nFLAG=true\nDATABASE_URL=postgres://u:s3cr3tpass@db/x\n")
	put(t, filepath.Join(dir, "secrets.txt"), "TOKEN='tok-abcdef'\n")
	put(t, filepath.Join(dir, "conf", "app.env"), "MULTI=\"multi-line-one\nmulti-line-two\"\n")
	put(t, filepath.Join(dir, "db_password.txt"), "filepw-123456\n")
	put(t, filepath.Join(dir, "README.md"), "true port 80 "+strings.Join(testSecrets[:6], " ")+" HUNTER2SECRET\n")
	// An earlier version of .env, which container logs and errors can still quote.
	put(t, filepath.Join(m.DataDir, "snapshots", "app", "20260101T000000.000000", "files", ".env"), "PASSWORD=oldpassword1\n")
	return m
}

func noSecrets(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range append(testSecrets, "commented-out") {
		if strings.Contains(strings.ToLower(string(b)), s) {
			t.Errorf("%q leaks in %s", s, b)
		}
	}
	return string(b)
}

func TestFilesRedacted(t *testing.T) {
	m := secretStack(t)
	files, err := m.FilesRedacted("app")
	if err != nil {
		t.Fatal(err)
	}
	noSecrets(t, files)
	if want := "DATABASE_URL=" + Hidden + "\nFLAG=" + Hidden + "\nPASSWORD=" + Hidden + "\nPORT=" + Hidden + "\n"; files[".env"] != want {
		t.Errorf(".env = %q", files[".env"])
	}
	if files["secrets.txt"] != "TOKEN="+Hidden+"\n" || files["db_password.txt"] != Hidden+"\n" {
		t.Errorf("env_file %q, secret file %q", files["secrets.txt"], files["db_password.txt"])
	}
	// Short values and booleans hide nothing elsewhere, and the compose file stays usable.
	if !strings.HasPrefix(files["README.md"], "true port 80 "+Hidden) || files["compose.yaml"] != secretCompose {
		t.Errorf("readme %q compose %q", files["README.md"], files["compose.yaml"])
	}
}

func TestProposeAPI(t *testing.T) {
	m := secretStack(t)
	ok := map[string][]byte{"compose.yaml": []byte("services: {}\n")}
	for name, files := range map[string]map[string][]byte{
		"an env file":            {".env": []byte("PASSWORD=x\n")},
		"a nested env file":      {"conf/app.env": []byte("A=1\n")},
		"a new env file":         {"other.env": []byte("A=1\n")},
		"a file env_file names":  {"secrets.txt": []byte("TOKEN=x\n")},
		"a secret file":          {"db_password.txt": []byte("x")},
		"a newly named env file": {"compose.yaml": []byte("services:\n  w:\n    env_file: vars.txt\n"), "vars.txt": []byte("A=1\n")},
		"the marker":             {"compose.yaml": []byte("x-a: " + Hidden + "\n")},
		"a delete":               {"README.md": nil},
		"a path outside":         {"../x": []byte("x")},
		"nothing":                {},
	} {
		if _, err := m.ProposeAPI("app", "ci@x.com · ci", files); err == nil {
			t.Errorf("%s: allowed", name)
		}
	}
	for _, stack := range []string{"nowhere", "../x", "warpdock"} {
		if _, err := m.ProposeAPI(stack, "ci@x.com · ci", ok); err == nil {
			t.Errorf("stack %s: allowed", stack)
		}
	}
	if _, err := m.ProposeAPI("app", "", ok); err == nil {
		t.Error("no author: allowed")
	}

	// It replaces only the same author's, and leaves Git's alone.
	m.Propose("app", Proposal{Source: "git", Commit: "a1"}, ok)
	for _, author := range []string{"ann@x.com · ci", "bob@x.com · ci", "ann@x.com · ci"} {
		time.Sleep(2 * time.Millisecond)
		if _, err := m.ProposeAPI("app", author, ok); err != nil {
			t.Fatal(err)
		}
	}
	list, _ := m.Proposals("app")
	got := ""
	for _, p := range list {
		got += p.Source + ":" + p.Author + " "
	}
	if got != "api:ann@x.com · ci api:bob@x.com · ci git: " {
		t.Errorf("proposals %q", got)
	}
}

func TestProposalsAndHistoryRedacted(t *testing.T) {
	m := secretStack(t)
	p, err := m.Propose("app", Proposal{Source: "git", Commit: "a1", Message: "set hunter2secret", Author: "Ada"},
		map[string][]byte{".env": []byte("PASSWORD=brandnewpass\n"), "note.md": []byte("brandnewpass hunter2secret")})
	if err != nil {
		t.Fatal(err)
	}
	m.settle(&journal{Stack: "app", Proposal: p.ID, Reason: "log said brandnewpass", SafeReason: "log said " + Hidden}, "rolled-back")

	list, err := m.ProposalsRedacted("app")
	if err != nil {
		t.Fatal(err)
	}
	if s := noSecrets(t, list); strings.Contains(s, "brandnewpass") || !strings.Contains(s, "log said "+Hidden) || !strings.Contains(s, p.ID) {
		t.Errorf("proposals %s", s)
	}
	detail, err := m.ProposalRedacted("app", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s := noSecrets(t, detail); strings.Contains(s, "brandnewpass") || !strings.Contains(s, "PASSWORD="+Hidden) {
		t.Errorf("proposal %s", s)
	}

	base := filepath.Join(m.DataDir, "snapshots", "app")
	put(t, filepath.Join(base, "20260102T000000.000000", manifestFile),
		`{"id":"20260102T000000.000000","outcome":"rolled-back","reason":"output: gone-secret-value","message":"filepw-123456"}`)
	put(t, filepath.Join(base, "20260103T000000.000000", manifestFile),
		`{"id":"20260103T000000.000000","outcome":"rolled-back","reason":"output: gone-secret-value","safeReason":"unhealthy: tok-abcdef"}`)
	hist, err := m.HistoryRedacted("app")
	if err != nil {
		t.Fatal(err)
	}
	// A reason recorded without its secrets hidden is not shown at all.
	if s := noSecrets(t, hist); strings.Contains(s, "gone-secret-value") || !strings.Contains(s, "unhealthy: "+Hidden) || !strings.Contains(s, "20260102T000000.000000") {
		t.Errorf("history %s", s)
	}
}

func TestRedactDeploy(t *testing.T) {
	m := secretStack(t)
	files := map[string][]byte{".env": []byte("PASSWORD=brought-by-this-deploy\n")}
	for _, r := range []*Result{{Reason: "said tok-abcdef", SafeReason: "said " + Hidden}, {Reason: "said gone-secret-value"}} {
		safe, err := m.RedactDeploy("app", files, r, nil)
		if s := noSecrets(t, safe); err != nil || strings.Contains(s, "gone-secret") || !strings.Contains(r.Reason, "said") {
			t.Errorf("%s %v (the panel's own result: %q)", s, err, r.Reason)
		}
	}
	for msg, want := range map[string]string{
		"bad value brought-by-this-deploy": "bad value " + Hidden,
		`invalid suffix: "ter2sec"`:        "the deploy failed, and the reason could quote a hidden value; a person can see it in the panel",
		ErrPlanChanged.Error():             ErrPlanChanged.Error(),
	} {
		in := errors.New(msg)
		if msg == ErrPlanChanged.Error() {
			in = ErrPlanChanged
		}
		if _, err := m.RedactDeploy("app", files, nil, in); err == nil || err.Error() != want {
			t.Errorf("%q became %v", msg, err)
		}
	}
}

func TestLeaks(t *testing.T) {
	s, err := secretStack(t).secrets("app", nil)
	if err != nil {
		t.Fatal(err)
	}
	for msg, want := range map[string]bool{
		`invalid suffix: "ter2sec"`:           true,
		`invalid port "` + Hidden + `"`:       false,
		"service web: build is not supported": false,
	} {
		if s.leaks(msg) != want {
			t.Errorf("leaks(%q) = %v", msg, !want)
		}
	}
}

// An included compose file names its env and secret files relative to its own folder.
func TestNestedSecretFiles(t *testing.T) {
	m := &Manager{StacksDir: t.TempDir(), DataDir: t.TempDir(), Self: "warpdock"}
	dir := filepath.Join(m.StacksDir, "app")
	put(t, filepath.Join(dir, "compose.yaml"), "include: [sub/compose.yaml]\n")
	put(t, filepath.Join(dir, "sub", "compose.yaml"), "services:\n  db:\n    image: postgres\n    env_file: vars.txt\nsecrets:\n  pw:\n    file: ./pw.txt\n")
	put(t, filepath.Join(dir, "sub", "vars.txt"), "POSTGRES_PASSWORD=nested-secret-1\n")
	put(t, filepath.Join(dir, "sub", "pw.txt"), "nested-secret-2\n")
	files, err := m.FilesRedacted("app")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(files)
	if strings.Contains(string(b), "nested-secret") {
		t.Errorf("nested secrets leak: %s", b)
	}
	if _, err := m.ProposeAPI("app", "k", map[string][]byte{"sub/vars.txt": []byte("X=1\n")}); err == nil {
		t.Error("a key proposed a nested env file")
	}
}
