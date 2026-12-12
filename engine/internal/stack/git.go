package stack

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport"
	gitssh "github.com/go-git/go-git/v5/plumbing/transport/ssh"
	"github.com/go-git/go-git/v5/storage/memory"
	"golang.org/x/crypto/ssh"

	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

// A Git stack takes its files from a branch of a repository. The host fetches it with a deploy
// key it made itself, so the private key never leaves the host. Each new commit becomes a
// proposal: deployed at once in auto mode, else waiting for a human.

// GitSource is what the panel sets.
type GitSource struct {
	URL      string `json:"url"`
	Branch   string `json:"branch"`
	Path     string `json:"path,omitempty"`     // the repository's subdirectory holding the stack
	Mode     string `json:"mode"`               // propose or auto
	Interval string `json:"interval,omitempty"` // between checks; default 5m
}

// GitState is what the host knows of a Git stack.
type GitState struct {
	GitSource
	PublicKey string    `json:"publicKey"`         // add it to the repository as a read-only deploy key
	HostKey   string    `json:"hostKey,omitempty"` // the SSH server's key, trusted on first use
	Seen      string    `json:"seen,omitempty"`    // the newest commit found on the branch
	Deployed  string    `json:"deployed,omitempty"`
	Tracked   []string  `json:"tracked"` // the files Git owns: those of the commit deployed last
	Checked   time.Time `json:"checked"`
	Error     string    `json:"error,omitempty"`
}

const (
	defaultGitInterval = 5 * time.Minute
	gitKeyFile         = "key"
	gitStateFile       = "state.json"
)

var (
	branchName = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
	scpURL     = regexp.MustCompile(`^([A-Za-z0-9._-]+)@([A-Za-z0-9.-]+):([^/].*)$`)
)

func (m *Manager) gitDir(stack string) string { return filepath.Join(m.DataDir, "git", stack) }

// checkGitURL allows SSH (ssh:// or user@host:path) and HTTPS without credentials: a token in
// the URL would pass through the panel.
func checkGitURL(raw string, allowFile bool) error {
	if scpURL.MatchString(raw) {
		return nil
	}
	if allowFile && filepath.IsAbs(raw) {
		return nil // tests: a repository on disk
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || strings.HasPrefix(u.Host, "-") {
		return fmt.Errorf("%q is not a repository URL: use ssh://, git@host:path or https://", raw)
	}
	switch {
	case u.Scheme == "ssh":
		return nil
	case u.Scheme == "https" && u.User == nil:
		return nil
	case u.Scheme == "https":
		return errors.New("put no credentials in the URL: the host has its own deploy key for SSH, and HTTPS is for public repositories")
	}
	return fmt.Errorf("%q: use ssh://, git@host:path or https://", raw)
}

func (src GitSource) interval() time.Duration {
	d, err := time.ParseDuration(src.Interval)
	if err != nil {
		return defaultGitInterval
	}
	return d
}

func (src *GitSource) check(allowFile bool) error {
	if err := checkGitURL(src.URL, allowFile); err != nil {
		return err
	}
	if !branchName.MatchString(src.Branch) || strings.HasPrefix(src.Branch, "-") || strings.Contains(src.Branch, "..") {
		return fmt.Errorf("%q is not a branch name", src.Branch)
	}
	src.Path = strings.Trim(src.Path, "/")
	if src.Path != "" && !FilePath(src.Path) {
		return fmt.Errorf("%q is not a directory inside the repository", src.Path)
	}
	if src.Mode != "propose" && src.Mode != "auto" {
		return fmt.Errorf("mode %q: use propose or auto", src.Mode)
	}
	if src.Interval != "" {
		d, err := time.ParseDuration(src.Interval)
		if err != nil || d < time.Minute || d > 24*time.Hour {
			return fmt.Errorf("interval %q: between 1m and 24h", src.Interval)
		}
	}
	return nil
}

// GitState returns a stack's Git link; nil when it has none.
func (m *Manager) GitState(stack string) (*GitState, error) {
	if !policy.StackName.MatchString(stack) {
		return nil, fmt.Errorf("%q is not a stack name", stack)
	}
	b, err := os.ReadFile(filepath.Join(m.gitDir(stack), gitStateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var st GitState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
	}
	st.Tracked = orEmpty(st.Tracked)
	return &st, nil
}

func (m *Manager) writeGit(stack string, st *GitState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := filepath.Join(m.gitDir(stack), gitStateFile+".tmp")
	if err := writeSync(tmp, b); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(m.gitDir(stack), gitStateFile))
}

// changeGit updates a stack's Git state under the lock.
func (m *Manager) changeGit(stack string, fn func(*GitState)) (*GitState, error) {
	m.gmu.Lock()
	defer m.gmu.Unlock()
	st, err := m.GitState(stack)
	if err != nil || st == nil {
		return st, err
	}
	fn(st)
	return st, m.writeGit(stack, st)
}

// GitLink links a stack to a branch, or changes its link. The first link makes the deploy key.
// It reaches no server: the first check does, and trusts the host key it meets then.
func (m *Manager) GitLink(stack string, src GitSource) (*GitState, error) {
	if !policy.StackName.MatchString(stack) {
		return nil, fmt.Errorf("%q is not a stack name", stack)
	}
	if stack == m.Self {
		return nil, fmt.Errorf("Warpdock does not change the stack it runs in (%s)", stack)
	}
	if err := src.check(m.allowFileURLs); err != nil {
		return nil, err
	}
	m.gmu.Lock()
	defer m.gmu.Unlock()
	st, err := m.GitState(stack)
	if err != nil {
		return nil, err
	}
	if st == nil {
		if err := os.MkdirAll(m.gitDir(stack), 0o700); err != nil {
			return nil, err
		}
		pub, err := makeKey(filepath.Join(m.gitDir(stack), gitKeyFile), stack)
		if err != nil {
			return nil, err
		}
		st = &GitState{PublicKey: pub, Tracked: []string{}}
	}
	if st.URL != src.URL || st.Branch != src.Branch || st.Path != src.Path {
		if hostOf(st.URL) != hostOf(src.URL) {
			st.HostKey = ""
		}
		st.Seen, st.Error = "", "" // another source: its head is new
	}
	st.GitSource = src
	if err := os.MkdirAll(filepath.Join(m.StacksDir, stack), 0o755); err != nil {
		return nil, err
	}
	return st, m.writeGit(stack, st)
}

// GitUnlink turns a Git stack back into a plain one: its files stay, the key and Git's
// waiting proposals go.
func (m *Manager) GitUnlink(stack string) error {
	if !policy.StackName.MatchString(stack) {
		return fmt.Errorf("%q is not a stack name", stack)
	}
	m.gmu.Lock()
	defer m.gmu.Unlock()
	if err := os.RemoveAll(m.gitDir(stack)); err != nil {
		return err
	}
	ps, _ := m.Proposals(stack)
	for _, p := range ps {
		if p.Source == "git" {
			m.Reject(stack, p.ID)
		}
	}
	return nil
}

func makeKey(file, stack string) (string, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	block, err := ssh.MarshalPrivateKey(priv, "warpdock "+stack)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(file, pem.EncodeToMemory(block), 0o600); err != nil {
		return "", err
	}
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", err
	}
	host, _ := os.Hostname()
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))) + " warpdock-" + stack + "@" + host, nil
}

func hostOf(raw string) string {
	if m := scpURL.FindStringSubmatch(raw); m != nil {
		return m[2]
	}
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return raw
}

// gitOwned refuses panel edits of the files Git owns: a push changes them.
func (m *Manager) gitOwned(stack string, proposed map[string][]byte) error {
	st, err := m.GitState(stack)
	if err != nil || st == nil {
		return err
	}
	for name := range proposed {
		if slices.Contains(st.Tracked, name) {
			return fmt.Errorf("%s comes from Git; push to change it", name)
		}
	}
	return nil
}

// auth is how the host proves itself to the server, and checks the server's key.
func (m *Manager) auth(stack string, st *GitState, seen *string) (transport.AuthMethod, error) {
	if !strings.HasPrefix(st.URL, "ssh://") && !scpURL.MatchString(st.URL) {
		return nil, nil
	}
	user := "git"
	if ep, err := transport.NewEndpoint(st.URL); err == nil && ep.User != "" {
		user = ep.User
	}
	pemBytes, err := os.ReadFile(filepath.Join(m.gitDir(stack), gitKeyFile))
	if err != nil {
		return nil, err
	}
	keys, err := gitssh.NewPublicKeys(user, pemBytes, "")
	if err != nil {
		return nil, err
	}
	keys.HostKeyCallback = func(host string, _ net.Addr, key ssh.PublicKey) error {
		fp := ssh.FingerprintSHA256(key)
		if st.HostKey != "" && st.HostKey != fp {
			return fmt.Errorf("the SSH host key of %s changed from %s to %s: if that is expected, link the stack again", host, st.HostKey, fp)
		}
		*seen = fp
		return nil
	}
	return keys, nil
}

// GitCheck looks for a new commit and, with one, proposes it; in auto mode it then deploys it
// in the background. force proposes the branch's head again unless it is deployed or waiting.
func (m *Manager) GitCheck(ctx context.Context, stack string, force bool) (*GitState, error) {
	st, p, err := m.gitSync(ctx, stack, force)
	if err != nil || p == nil || st.Mode != "auto" {
		return st, err
	}
	go m.applyProposal(context.WithoutCancel(ctx), stack, p)
	return st, nil
}

// GitSync is GitCheck without the deploy.
func (m *Manager) GitSync(ctx context.Context, stack string, force bool) (*GitState, error) {
	st, _, err := m.gitSync(ctx, stack, force)
	return st, err
}

func (m *Manager) gitSync(ctx context.Context, stack string, force bool) (*GitState, *Proposal, error) {
	st, err := m.GitState(stack)
	if err != nil {
		return nil, nil, err
	}
	if st == nil {
		return nil, nil, fmt.Errorf("stack %s is not linked to Git", stack)
	}
	hostKey, prev := st.HostKey, st.Error
	head, files, msg, err := m.fetch(ctx, stack, st, &hostKey, force)
	var p *Proposal
	if err == nil && files != nil {
		p, err = m.propose(stack, Proposal{Source: "git", Commit: head.Hash().String(), Message: msg.title, Author: msg.author}, files, st.Mode == "propose")
	}
	st, werr := m.changeGit(stack, func(s *GitState) {
		s.Checked, s.Error = time.Now().UTC(), ""
		if hostKey != "" {
			s.HostKey = hostKey
		}
		if err != nil {
			s.Error = err.Error()
		} else if head != nil {
			s.Seen = head.Hash().String()
		}
	})
	if err != nil {
		if prev != err.Error() { // told once, not at every check
			m.notify("git.failed", stack, "", "Reading the Git repository of %s failed: %s", stack, err)
		}
		return st, nil, err
	}
	return st, p, werr
}

type commitInfo struct{ title, author string }

// fetch returns the branch's head and, if it is to be proposed, the files it puts in the stack
// (nil: delete a file Git owned).
func (m *Manager) fetch(ctx context.Context, stack string, st *GitState, hostKey *string, force bool) (*plumbing.Reference, map[string][]byte, commitInfo, error) {
	auth, err := m.auth(stack, st, hostKey)
	if err != nil {
		return nil, nil, commitInfo{}, err
	}
	ref := plumbing.NewBranchReferenceName(st.Branch)
	remote := git.NewRemote(memory.NewStorage(), &config.RemoteConfig{Name: "origin", URLs: []string{st.URL}})
	refs, err := remote.ListContext(ctx, &git.ListOptions{Auth: auth})
	if err != nil {
		return nil, nil, commitInfo{}, err
	}
	i := slices.IndexFunc(refs, func(r *plumbing.Reference) bool { return r.Name() == ref })
	if i < 0 {
		return nil, nil, commitInfo{}, fmt.Errorf("the repository has no branch %s", st.Branch)
	}
	head := refs[i]
	h := head.Hash().String()
	waiting := false
	if ps, err := m.Proposals(stack); err == nil {
		waiting = slices.ContainsFunc(ps, func(p Proposal) bool { return p.Source == "git" && p.Commit == h })
	}
	if h == st.Deployed || waiting || (h == st.Seen && !force) {
		return plumbing.NewHashReference(ref, head.Hash()), nil, commitInfo{}, nil
	}

	// A fresh shallow fetch for each new commit: small, and no repository state to go stale.
	tmp, err := os.MkdirTemp(m.gitDir(stack), "fetch-")
	if err != nil {
		return nil, nil, commitInfo{}, err
	}
	defer os.RemoveAll(tmp)
	repo, err := git.PlainInit(tmp, true)
	if err != nil {
		return nil, nil, commitInfo{}, err
	}
	if _, err := repo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{st.URL}}); err != nil {
		return nil, nil, commitInfo{}, err
	}
	err = repo.FetchContext(ctx, &git.FetchOptions{
		RemoteName: "origin", Auth: auth, Depth: 1, Tags: git.NoTags, Force: true,
		RefSpecs: []config.RefSpec{config.RefSpec("+" + ref.String() + ":refs/remotes/origin/" + st.Branch)},
	})
	if err != nil && !errors.Is(err, git.NoErrAlreadyUpToDate) {
		return nil, nil, commitInfo{}, err
	}
	commit, err := repo.CommitObject(head.Hash())
	if err != nil {
		return nil, nil, commitInfo{}, err
	}
	files, err := readTree(commit, st.Path)
	if err != nil {
		return nil, nil, commitInfo{}, err
	}
	for _, name := range st.Tracked {
		if _, ok := files[name]; !ok {
			files[name] = nil
		}
	}
	title, _, _ := strings.Cut(strings.TrimSpace(commit.Message), "\n")
	return plumbing.NewHashReference(ref, head.Hash()), files, commitInfo{title: title, author: commit.Author.Name}, nil
}

// readTree reads the stack's files from a commit, straight from its objects: nothing is checked
// out, so the repository cannot plant a symlink on the host.
func readTree(commit *object.Commit, dir string) (map[string][]byte, error) {
	tree, err := commit.Tree()
	if err != nil {
		return nil, err
	}
	if dir != "" {
		if tree, err = tree.Tree(dir); err != nil {
			return nil, fmt.Errorf("the commit has no directory %s", dir)
		}
	}
	files := map[string][]byte{}
	total := 0
	w := object.NewTreeWalker(tree, true, nil)
	defer w.Close()
	for {
		name, e, err := w.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch e.Mode {
		case filemode.Dir:
			continue
		case filemode.Symlink:
			return nil, fmt.Errorf("%s is a symlink; Warpdock does not write those", name)
		case filemode.Submodule:
			return nil, fmt.Errorf("%s is a submodule; Warpdock does not fetch those", name)
		}
		if !FilePath(name) {
			return nil, fmt.Errorf("%s: files must be at most %d folders deep, outside .git", name, maxDepth)
		}
		if len(files) >= maxEntries {
			return nil, fmt.Errorf("more than %d files", maxEntries)
		}
		blob, err := tree.TreeEntryFile(&e)
		if err != nil {
			return nil, err
		}
		if blob.Size > maxFile {
			return nil, fmt.Errorf("%s is larger than 1 MiB", name)
		}
		if total += int(blob.Size); total > maxFiles {
			return nil, errors.New("the stack's files add up to more than 4 MiB")
		}
		r, err := blob.Reader()
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			return nil, err
		}
		files[path.Clean(name)] = b
	}
	if !slices.ContainsFunc(composeFiles, func(f string) bool { _, ok := files[f]; return ok }) {
		return nil, fmt.Errorf("no compose.yaml in %s", cmpOr(dir, "the repository's top folder"))
	}
	return files, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// applyProposal deploys a proposal of an auto-mode stack. If it cannot, the proposal keeps
// waiting for a human, and people hear why.
func (m *Manager) applyProposal(ctx context.Context, stack string, p *Proposal) {
	err := func() error {
		plan, err := m.PlanProposal(ctx, stack, p.ID)
		if err != nil {
			return err
		}
		if len(plan.Violations) > 0 {
			return fmt.Errorf("the host's policy refuses it: %s", plan.Violations[0].Error())
		}
		_, err = m.Deploy(ctx, stack, nil, plan.Hash, DeployOptions{Proposal: p.ID})
		return err
	}()
	if err == nil {
		return
	}
	m.log().Error("auto-deploying a proposal", "stack", stack, "source", p.Source, "commit", p.Commit, "error", err)
	if p.Source == "git" {
		m.notify("git.failed", stack, "", "Commit %.7s of %s was not deployed: %s. It waits for approval.", p.Commit, stack, err)
	} else {
		m.notify("hook.failed", stack, "", "The images a deploy hook pulled for %s were not deployed: %s. They wait for approval.", stack, err)
	}
}

// gitDeployed records that a commit now runs: its files are Git's from here on.
func (m *Manager) gitDeployed(stack, commit string, files []string) {
	_, err := m.changeGit(stack, func(s *GitState) { s.Deployed, s.Tracked = commit, slices.Sorted(slices.Values(files)) })
	if err != nil {
		m.log().Error("recording a Git deploy", "stack", stack, "error", err)
	}
}

// RunGit checks each Git stack when its interval has passed. It returns when ctx ends.
func (m *Manager) RunGit(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		m.gitRound(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (m *Manager) gitRound(ctx context.Context, now time.Time) {
	entries, _ := os.ReadDir(filepath.Join(m.DataDir, "git"))
	for _, e := range entries {
		stack := e.Name()
		if !e.IsDir() || !policy.StackName.MatchString(stack) || stack == m.Self || ctx.Err() != nil {
			continue
		}
		st, err := m.GitState(stack)
		if err != nil || st == nil {
			continue
		}
		// Spread checks out per stack, so a host with many stacks sends no burst.
		h := fnv.New32a()
		h.Write([]byte(stack))
		due := st.interval() - time.Duration(h.Sum32()%30)*time.Second
		if now.Sub(st.Checked) < due {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		_, err = m.GitCheck(cctx, stack, false)
		cancel()
		if err != nil {
			m.log().Warn("git check", "stack", stack, "error", err)
		}
	}
}
