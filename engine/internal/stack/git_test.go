package stack

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// testRepo is a repository on disk that the tests commit to; its path is its URL.
type testRepo struct {
	t   *testing.T
	dir string
	r   *git.Repository
}

func newRepo(t *testing.T) *testRepo {
	t.Helper()
	dir := t.TempDir()
	r, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, plumbing.NewBranchReferenceName("main"))); err != nil {
		t.Fatal(err)
	}
	return &testRepo{t: t, dir: dir, r: r}
}

// commit writes files ("" deletes, "->x" makes a symlink to x) and commits them.
func (tr *testRepo) commit(msg string, files map[string]string) string {
	tr.t.Helper()
	for name, body := range files {
		p := filepath.Join(tr.dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		switch {
		case body == "":
			os.Remove(p)
		case strings.HasPrefix(body, "->"):
			os.Symlink(strings.TrimPrefix(body, "->"), p)
		default:
			os.WriteFile(p, []byte(body), 0o644)
		}
	}
	w, err := tr.r.Worktree()
	if err != nil {
		tr.t.Fatal(err)
	}
	if err := w.AddWithOptions(&git.AddOptions{All: true}); err != nil {
		tr.t.Fatal(err)
	}
	h, err := w.Commit(msg, &git.CommitOptions{All: true, Author: &object.Signature{Name: "Ada", Email: "ada@example.com", When: time.Now()}})
	if err != nil {
		tr.t.Fatal(err)
	}
	return h.String()
}

func gitManager(t *testing.T) *Manager {
	return &Manager{StacksDir: t.TempDir(), DataDir: t.TempDir(), allowFileURLs: true}
}

func TestGitSyncProposes(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	c1 := repo.commit("first\n\nbody", map[string]string{"compose.yaml": "services: {}\n", "conf/app.env": "A=1\n", "README.md": "hi\n"})
	m := gitManager(t)
	st, err := m.GitLink("app", GitSource{URL: repo.dir, Branch: "main", Mode: "propose"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(st.PublicKey, "ssh-ed25519 ") {
		t.Errorf("public key %q", st.PublicKey)
	}
	if b, err := os.ReadFile(filepath.Join(m.DataDir, "git", "app", "key")); err != nil || strings.Contains(st.PublicKey, string(b)) {
		t.Errorf("private key: %v", err)
	}
	if info, err := os.Stat(filepath.Join(m.StacksDir, "app")); err != nil || !info.IsDir() {
		t.Error("linking a new stack did not create its directory")
	}
	if _, err := m.GitSync(ctx, "app", false); err != nil {
		t.Fatal(err)
	}
	ps, _ := m.Proposals("app")
	if len(ps) != 1 || ps[0].Commit != c1 || ps[0].Message != "first" || ps[0].Author != "Ada" || strings.Join(ps[0].Files, ",") != "README.md,compose.yaml,conf/app.env" {
		t.Fatalf("proposals %+v", ps)
	}
	// Nothing new: nothing proposed again.
	st, err = m.GitSync(ctx, "app", false)
	if err != nil || st.Seen != c1 || st.Checked.IsZero() {
		t.Fatalf("second sync: %+v %v", st, err)
	}
	if ps2, _ := m.Proposals("app"); len(ps2) != 1 || ps2[0].ID != ps[0].ID {
		t.Errorf("proposed again: %+v", ps2)
	}

	// Once c1 is deployed, Git owns its files: deleting one in the repo deletes it on the host,
	// a host-only file is never touched, and the panel may not edit a tracked file.
	j := &journal{ID: "d1", Stack: "app", Trigger: "git", Proposal: ps[0].ID, Commit: c1, Files: map[string]bool{}}
	os.MkdirAll(filepath.Dir(m.journalPath("app")), 0o700)
	m.finish(j, "deployed")
	if st, _ := m.GitState("app"); st.Deployed != c1 || strings.Join(st.Tracked, ",") != "README.md,compose.yaml,conf/app.env" {
		t.Fatalf("after the deploy: %+v", st)
	}
	// Rejected or deployed, the same commit is proposed again only when asked to.
	if _, err := m.GitSync(ctx, "app", true); err != nil {
		t.Fatal(err)
	}
	if ps, _ := m.Proposals("app"); len(ps) != 0 {
		t.Errorf("the deployed commit was proposed again: %+v", ps)
	}
	os.WriteFile(filepath.Join(m.StacksDir, "app", ".env"), []byte("SECRET=1\n"), 0o600)
	if err := m.gitOwned("app", map[string][]byte{"conf/app.env": nil}); err == nil || !strings.Contains(err.Error(), "Git") {
		t.Errorf("editing a tracked file: %v", err)
	}
	if err := m.gitOwned("app", map[string][]byte{".env": []byte("X=1\n")}); err != nil {
		t.Errorf("editing a host-only file: %v", err)
	}
	if _, err := m.Plan(ctx, "app", map[string][]byte{"compose.yaml": []byte("x")}); err == nil || !strings.Contains(err.Error(), "Git") {
		t.Errorf("Plan of a tracked file: %v", err)
	}
	c2 := repo.commit("second", map[string]string{"conf/app.env": "", "compose.yaml": "services: {web: {image: busybox}}\n"})
	if _, err := m.GitSync(ctx, "app", false); err != nil {
		t.Fatal(err)
	}
	ps, _ = m.Proposals("app")
	if len(ps) != 1 || ps[0].Commit != c2 || strings.Join(ps[0].Deletes, ",") != "conf/app.env" || strings.Join(ps[0].Files, ",") != "README.md,compose.yaml" {
		t.Fatalf("after c2: %+v", ps)
	}

	// Unlinking forgets the key and Git's claim on the files, and its waiting proposals.
	if err := m.GitUnlink("app"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.DataDir, "git", "app")); !os.IsNotExist(err) {
		t.Error("git state left behind")
	}
	if err := m.gitOwned("app", map[string][]byte{"compose.yaml": nil}); err != nil {
		t.Errorf("after unlink: %v", err)
	}
	if ps, _ := m.Proposals("app"); len(ps) != 0 {
		t.Errorf("git proposals left: %+v", ps)
	}
}

func TestGitSyncReadsASubdirectory(t *testing.T) {
	repo := newRepo(t)
	repo.commit("x", map[string]string{"stacks/app/compose.yaml": "services: {}\n", "stacks/app/conf/a.conf": "a\n", "stacks/other/compose.yaml": "services: {}\n"})
	m := gitManager(t)
	if _, err := m.GitLink("app", GitSource{URL: repo.dir, Branch: "main", Path: "stacks/app", Mode: "propose"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.GitSync(context.Background(), "app", false); err != nil {
		t.Fatal(err)
	}
	if ps, _ := m.Proposals("app"); len(ps) != 1 || strings.Join(ps[0].Files, ",") != "compose.yaml,conf/a.conf" {
		t.Errorf("proposals %+v", ps)
	}
}

func TestGitSyncRefuses(t *testing.T) {
	cases := map[string]map[string]string{
		"symlink":    {"compose.yaml": "services: {}\n", "link.env": "->/etc/hostname"},
		"no compose": {"README.md": "hi\n"},
		"too deep":   {"compose.yaml": "services: {}\n", "a/b/c/d/e/f.txt": "x"},
		"too large":  {"compose.yaml": "services: {}\n", "big.bin": strings.Repeat("x", maxFile+1)},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			repo := newRepo(t)
			repo.commit("x", files)
			m := gitManager(t)
			if _, err := m.GitLink("app", GitSource{URL: repo.dir, Branch: "main", Mode: "propose"}); err != nil {
				t.Fatal(err)
			}
			st, err := m.GitSync(context.Background(), "app", false)
			if err == nil {
				t.Fatal("synced")
			}
			t.Log(err)
			if st == nil || st.Error == "" {
				t.Errorf("error not recorded: %+v", st)
			}
			if ps, _ := m.Proposals("app"); len(ps) != 0 {
				t.Errorf("proposed %+v", ps)
			}
		})
	}
}

func TestGitLinkChecksTheSource(t *testing.T) {
	m := &Manager{StacksDir: t.TempDir(), DataDir: t.TempDir(), Self: "warpdock"}
	for _, src := range []GitSource{
		{URL: "/srv/repo", Branch: "main", Mode: "propose"},
		{URL: "file:///srv/repo", Branch: "main", Mode: "propose"},
		{URL: "http://example.com/r.git", Branch: "main", Mode: "propose"},
		{URL: "https://user:token@example.com/r.git", Branch: "main", Mode: "propose"},
		{URL: "git://example.com/r.git", Branch: "main", Mode: "propose"},
		{URL: "ssh://git@example.com/r.git", Branch: "", Mode: "propose"},
		{URL: "ssh://git@example.com/r.git", Branch: "main", Mode: "sometimes"},
		{URL: "ssh://git@example.com/r.git", Branch: "main", Mode: "auto", Path: "../x"},
		{URL: "ssh://git@example.com/r.git", Branch: "main", Mode: "auto", Interval: "10s"},
		{URL: "ssh://git@example.com/r.git", Branch: "-x", Mode: "auto"},
	} {
		if _, err := m.GitLink("app", src); err == nil {
			t.Errorf("accepted %+v", src)
		}
	}
	if _, err := m.GitLink("warpdock", GitSource{URL: "https://example.com/r.git", Branch: "main", Mode: "auto"}); err == nil {
		t.Error("linked its own stack")
	}
	for _, u := range []string{"ssh://git@example.com:2222/r.git", "git@github.com:org/repo.git", "https://example.com/r.git"} {
		if err := checkGitURL(u, false); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
}

func TestHookChecksAGitStack(t *testing.T) {
	repo := newRepo(t)
	c1 := repo.commit("x", map[string]string{"compose.yaml": "services: {}\n"})
	m := gitManager(t)
	if _, err := m.GitLink("app", GitSource{URL: repo.dir, Branch: "main", Mode: "propose"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Hook(context.Background(), "app", "nope"); err == nil {
		t.Error("unknown mode accepted")
	}
	// The Git stack's own mode decides; the hook's is for stacks without Git.
	if err := m.Hook(context.Background(), "app", "auto"); err != nil {
		t.Fatal(err)
	}
	if ps, _ := m.Proposals("app"); len(ps) != 1 || ps[0].Commit != c1 {
		t.Errorf("proposals %+v", ps)
	}
	if err := m.Hook(context.Background(), "../x", "auto"); err == nil {
		t.Error("bad stack name accepted")
	}
}
