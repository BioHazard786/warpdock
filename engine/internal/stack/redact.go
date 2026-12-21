// What API keys read of a stack: the same answers the panel gets, with the values of its env and
// secret files hidden, and the one way a key leaves files behind, as a proposal for a human.
package stack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/compose-spec/compose-go/v2/dotenv"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
	"go.yaml.in/yaml/v4"

	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

// Hidden takes a secret's place in what API keys read. No key may write a file holding it.
const Hidden = "__warpdock_hidden__"

const (
	minSecret = 4 // shorter values would blank out half a config file, and are not secrets
	maxTail   = 500
	maxLog    = 256 << 10
	// A rollback's reason recorded before reasons were kept with their secrets hidden.
	noReason = "It rolled back; a person can see why in the panel."
)

var (
	envLine = regexp.MustCompile(`^\s*(?:export\s+)?[\w.-]+\s*[=:](.*)$`)
	envKey  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,59}$`)
)

// secrets is what to hide of one stack: which files are env or secret files, and their values.
type secrets struct {
	env, whole map[string]bool // named by env_file, and by a compose secret
	values     []string
	re         *regexp.Regexp // nil: nothing to hide
}

func (s *secrets) isEnv(name string) bool {
	base := path.Base(name)
	return s.env[name] || strings.HasSuffix(base, ".env") || strings.HasPrefix(base, ".env.")
}

func isYAML(name string) bool { return path.Ext(name) == ".yaml" || path.Ext(name) == ".yml" }

// declare notes the env and secret files the compose file name names. An included file names them
// from its own folder; the path as written is kept too, so a doubt hides more.
func (s *secrets) declare(name string, b []byte) {
	note := func(to map[string]bool, p string) {
		to[path.Clean(p)] = true
		to[path.Join(path.Dir(name), p)] = true
	}
	var doc struct {
		Services map[string]map[string]any `yaml:"services"`
		Secrets  map[string]map[string]any `yaml:"secrets"`
	}
	if yaml.Unmarshal(b, &doc) != nil {
		return
	}
	for _, svc := range doc.Services {
		list, ok := svc["env_file"].([]any)
		if !ok {
			list = []any{svc["env_file"]}
		}
		for _, e := range list {
			if m, ok := e.(map[string]any); ok {
				e = m["path"]
			}
			if p, ok := e.(string); ok {
				note(s.env, p)
			}
		}
	}
	for _, sec := range doc.Secrets {
		if p, ok := sec["file"].(string); ok {
			note(s.whole, p)
		}
	}
}

// add takes a value line by line, in the forms errors and logs quote it in.
func (s *secrets) add(v string) {
	for line := range strings.SplitSeq(v, "\n") {
		line = strings.TrimSpace(line)
		if len(line) < minSecret || line == "true" || line == "false" {
			continue
		}
		quoted := strconv.Quote(line)
		j, _ := json.Marshal(line)
		s.values = append(s.values, line, quoted[1:len(quoted)-1], string(j[1:len(j)-1]),
			url.QueryEscape(line), strings.ReplaceAll(line, "$", "$$"))
	}
}

// collect takes the values of one env or secret file.
func (s *secrets) collect(name string, b []byte) {
	if s.whole[name] {
		s.add(string(b))
	}
	if !s.isEnv(name) {
		return
	}
	vars, err := dotenv.UnmarshalBytesWithLookup(b, noLookup)
	for _, v := range vars {
		s.add(v)
		if u, err := url.Parse(v); err == nil && u.User != nil {
			p, _ := u.User.Password()
			s.add(p)
		}
	}
	// As written too: escapes and quotes make the parsed value differ from the text.
	for line := range strings.SplitSeq(string(b), "\n") {
		if m := envLine.FindStringSubmatch(line); m != nil {
			s.add(strings.Trim(strings.TrimSpace(m[1]), `"'`))
		} else if err != nil {
			s.add(line)
		}
	}
}

// secrets gathers what to hide from the stack's files, the earlier versions its history keeps,
// waiting proposals and the files a request brings: logs and errors can quote any of them.
func (m *Manager) secrets(stack string, proposed map[string][]byte) (*secrets, error) {
	if !policy.StackName.MatchString(stack) {
		return nil, fmt.Errorf("%q is not a stack name", stack)
	}
	s := &secrets{env: map[string]bool{}, whole: map[string]bool{}}
	dir := filepath.Join(m.StacksDir, stack)
	dirs := []string{dir}
	for _, kept := range []string{"snapshots", "proposals"} {
		base := filepath.Join(m.DataDir, kept, stack)
		entries, err := os.ReadDir(base)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		for _, e := range entries {
			dirs = append(dirs, filepath.Join(base, e.Name(), "files"))
		}
	}
	data := dataDirs(dir, m.StacksDir, stack)

	// Which files are secret is only known once every compose file is read, so twice over.
	walk := func(visit func(root *os.Root, name string)) error {
		for i, d := range dirs {
			root, err := os.OpenRoot(d)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			fs.WalkDir(root.FS(), ".", func(name string, e fs.DirEntry, err error) error {
				switch {
				case err != nil:
				case e.IsDir() && (e.Name() == ".git" || (i == 0 && data[name])):
					return fs.SkipDir
				case e.Type().IsRegular():
					visit(root, name)
				}
				return nil
			})
			root.Close()
		}
		return nil
	}
	read := func(root *os.Root, name string) []byte {
		f, err := root.Open(name)
		if err != nil {
			return nil
		}
		defer f.Close()
		b, _ := io.ReadAll(io.LimitReader(f, maxFile))
		return b
	}
	err := walk(func(root *os.Root, name string) {
		if isYAML(name) {
			s.declare(name, read(root, name))
		}
	})
	if err != nil {
		return nil, err
	}
	for name, b := range proposed {
		if isYAML(name) {
			s.declare(name, b)
		}
	}
	err = walk(func(root *os.Root, name string) {
		if s.isEnv(name) || s.whole[name] {
			s.collect(name, read(root, name))
		}
	})
	if err != nil {
		return nil, err
	}
	for name, b := range proposed {
		s.collect(name, b)
	}
	// A named file may lie in a data directory, which the walk leaves out.
	if root, err := os.OpenRoot(dir); err == nil {
		defer root.Close()
		for _, names := range []map[string]bool{s.env, s.whole} {
			for name := range names {
				s.collect(name, read(root, name))
			}
		}
	}

	slices.SortFunc(s.values, func(a, b string) int { // the longer first, so it is hidden whole
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
	s.values = slices.Compact(s.values)
	if len(s.values) > 0 {
		quoted := make([]string, len(s.values))
		for i, v := range s.values {
			quoted[i] = regexp.QuoteMeta(v)
		}
		if s.re, err = regexp.Compile("(?i)(?:" + strings.Join(quoted, "|") + ")"); err != nil {
			return nil, errors.New("the stack's secrets are too many to hide, so nothing of it is shown to API keys")
		}
	}
	return s, nil
}

func (s *secrets) text(v string) string {
	if s.re == nil {
		return v
	}
	return s.re.ReplaceAllLiteralString(v, Hidden)
}

// leaks reports whether any 4 characters of a secret show in msg: parsers quote parts of a value
// they reject, which hiding whole values misses.
func (s *secrets) leaks(msg string) bool {
	msg = strings.ToLower(strings.ReplaceAll(msg, Hidden, ""))
	for _, v := range s.values {
		v = strings.ToLower(v)
		for i := 0; i+minSecret <= len(v); i++ {
			if strings.Contains(msg, v[i:i+minSecret]) {
				return true
			}
		}
	}
	return false
}

// untouched are the fields a key sends back or compares, which hiding must not alter.
var untouched = map[string]bool{"id": true, "hash": true, "commit": true, "source": true,
	"outcome": true, "kind": true, "trigger": true, "created": true, "started": true, "finished": true}

// json hides secrets in every string of v as it goes over the wire.
func (s *secrets) json(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	var walk func(any) any
	walk = func(v any) any {
		switch v := v.(type) {
		case string:
			return s.text(v)
		case []any:
			for i := range v {
				v[i] = walk(v[i])
			}
		case map[string]any:
			for k := range v {
				if !untouched[k] {
					v[k] = walk(v[k])
				}
			}
		}
		return v
	}
	return walk(out), nil
}

// hiddenEnv is an env file as its names only. Comments go too: old values sit in them.
func hiddenEnv(b []byte) string {
	vars, err := dotenv.UnmarshalBytesWithLookup(b, noLookup)
	if err != nil {
		return "# " + Hidden + " (this file could not be read)\n"
	}
	var out strings.Builder
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		// A pasted multi-line value parses into "names" that are pieces of it.
		if envKey.MatchString(k) && !strings.HasPrefix(vars[k], "=") {
			out.WriteString(k + "=" + Hidden + "\n")
		}
	}
	return out.String()
}

// file is one file as a key may read it.
func (s *secrets) file(name, content string) string {
	switch {
	case s.whole[name]:
		return Hidden + "\n"
	case s.isEnv(name):
		return hiddenEnv([]byte(content))
	}
	return s.text(content)
}

// FilesRedacted is Files with secrets hidden.
func (m *Manager) FilesRedacted(stack string) (map[string]string, error) {
	files, err := m.Files(stack)
	if err != nil {
		return nil, err
	}
	s, err := m.secrets(stack, nil)
	if err != nil {
		return nil, err
	}
	for name, content := range files {
		files[name] = s.file(name, content)
	}
	return files, nil
}

// Unmarked refuses files holding the placeholder: writing one would replace a secret with it.
func Unmarked(files map[string][]byte) error {
	for name, b := range files {
		if bytes.Contains(b, []byte(Hidden)) {
			return fmt.Errorf("%s holds %s, which stands for a hidden value; leave the file out to keep it as it is", name, Hidden)
		}
	}
	return nil
}

// PlanRedacted is Plan or PlanProposal with secrets hidden. It asks no registry about an image:
// files a key sends could name one after a secret.
func (m *Manager) PlanRedacted(ctx context.Context, stack string, files map[string][]byte, proposal string) (any, error) {
	var err error
	if proposal != "" {
		files, _, err = m.proposed(stack, proposal)
	} else if err = Unmarked(files); err == nil {
		err = m.gitOwned(stack, files)
	}
	if err != nil {
		return nil, err
	}
	s, err := m.secrets(stack, files)
	if err != nil {
		return nil, err
	}
	p, err := m.planFiles(ctx, stack, files, true)
	if err != nil {
		msg := s.text(err.Error())
		if files != nil && s.leaks(msg) {
			msg = "planning failed, and the reason could quote a hidden value; a person can see it in the panel"
		}
		return nil, errors.New(msg)
	}
	return s.json(p)
}

// RedactDeploy is a deploy's answer as an API key may see it. files are those it brought.
func (m *Manager) RedactDeploy(stack string, files map[string][]byte, r *Result, err error) (*Result, error) {
	if r != nil && r.Reason != "" {
		c := *r
		if c.Reason = c.SafeReason; c.Reason == "" {
			c.Reason = noReason
		}
		r = &c
	}
	if err == nil || errors.Is(err, ErrPlanChanged) {
		return r, err
	}
	msg := "the deploy failed, and the reason could quote a hidden value; a person can see it in the panel"
	if s, serr := m.secrets(stack, files); serr == nil {
		if text := s.text(err.Error()); !s.leaks(text) {
			msg = text
		}
	}
	return r, errors.New(msg)
}

// ProposeAPI stores a key's files for a human to approve: text files only, none deleted, and no
// env or secret file, whose values the key never saw.
func (m *Manager) ProposeAPI(stack, author string, files map[string][]byte) (*Proposal, error) {
	switch {
	case stack == m.Self || !m.managed(stack):
		return nil, fmt.Errorf("stack %s is not managed by Warpdock here", stack)
	case author == "":
		return nil, errors.New("author is required")
	case len(files) == 0 || len(files) > maxEntries:
		return nil, fmt.Errorf("propose between 1 and %d files", maxEntries)
	}
	total := 0
	for name, b := range files {
		if b == nil {
			return nil, fmt.Errorf("%s: a proposal from a key cannot delete files", name)
		}
		if total += len(b); len(b) > maxFile || total > maxFiles {
			return nil, fmt.Errorf("%s: files are limited to 1 MiB each and 4 MiB in all", name)
		}
	}
	if err := Unmarked(files); err != nil {
		return nil, err
	}
	s, err := m.secrets(stack, files)
	if err != nil {
		return nil, err
	}
	for name := range files {
		if s.isEnv(name) || s.whole[name] {
			return nil, fmt.Errorf("%s holds secrets; change it in the panel", name)
		}
	}
	if err := m.gitOwned(stack, files); err != nil {
		return nil, err
	}
	return m.Propose(stack, Proposal{Source: "api", Author: author}, files)
}

// ProposalsRedacted is Proposals with secrets hidden.
func (m *Manager) ProposalsRedacted(stack string) (any, error) {
	ps, err := m.Proposals(stack)
	if err != nil {
		return nil, err
	}
	s, err := m.secrets(stack, nil)
	if err != nil {
		return nil, err
	}
	for i := range ps {
		ps[i].redactReason()
	}
	return s.json(map[string]any{"proposals": ps})
}

func (p *Proposal) redactReason() {
	if p.Reason != "" {
		p.Reason = p.SafeReason
		if p.Reason == "" {
			p.Reason = noReason
		}
	}
	p.SafeReason = ""
}

// ProposalRedacted is ProposalFiles with secrets hidden.
func (m *Manager) ProposalRedacted(stack, id string) (any, error) {
	d, err := m.ProposalFiles(stack, id)
	if err != nil {
		return nil, err
	}
	files, _, err := m.proposed(stack, id)
	if err != nil {
		return nil, err
	}
	s, err := m.secrets(stack, files)
	if err != nil {
		return nil, err
	}
	for name, content := range d.Files {
		d.Files[name] = s.file(name, content)
	}
	d.redactReason()
	return s.json(d)
}

// HistoryRedacted is History with secrets hidden.
func (m *Manager) HistoryRedacted(stack string) (any, error) {
	h, err := m.History(stack)
	if err != nil {
		return nil, err
	}
	s, err := m.secrets(stack, nil)
	if err != nil {
		return nil, err
	}
	for i, e := range h {
		if e.Reason != "" {
			h[i].Reason = e.SafeReason
			if e.SafeReason == "" {
				h[i].Reason = noReason
			}
		}
	}
	return s.json(map[string]any{"deploys": h})
}

// safeReason hides secrets in why a deploy is rolling back, while its files are still there to
// say what they are. "" if that cannot be done.
func (m *Manager) safeReason(stack, reason string) string {
	s, err := m.secrets(stack, nil)
	if err != nil {
		return ""
	}
	return s.text(reason)
}

// LogsTail returns the last lines of one of the stack's containers, secrets hidden.
func (m *Manager) LogsTail(ctx context.Context, stack, container string, tail int) ([]string, error) {
	if stack == m.Self {
		return nil, fmt.Errorf("API keys do not read Warpdock's own logs")
	}
	s, err := m.secrets(stack, nil)
	if err != nil {
		return nil, err
	}
	c, err := m.Guard.Client("")
	if err != nil {
		return nil, err
	}
	defer c.Close()
	cs, err := listStack(ctx, c, stack)
	if err != nil {
		return nil, err
	}
	id := ""
	for _, ct := range cs {
		if ct.ID == container || slices.Contains(ct.Names, "/"+container) {
			id = ct.ID
		}
	}
	if id == "" {
		return nil, fmt.Errorf("no container %s in stack %s", container, stack)
	}
	info, err := c.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return nil, err
	}
	rc, err := c.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Timestamps: true, Tail: strconv.Itoa(min(max(tail, 1), maxTail)),
	})
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	const readLimit = 4 << 20
	raw := &io.LimitedReader{R: rc, N: readLimit}
	var out bytes.Buffer
	if info.Container.Config != nil && info.Container.Config.Tty {
		_, err = io.Copy(&out, raw)
	} else {
		_, err = stdcopy.StdCopy(&out, &out, raw)
	}
	if err != nil && raw.N > 0 {
		return nil, err
	}
	text := out.String()
	if raw.N == 0 { // cut mid-line, perhaps through a secret
		text = text[:strings.LastIndexByte(text, '\n')+1]
	}
	// Hidden first and cut after, so a cut never leaves half a secret.
	if text = s.text(text); len(text) > maxLog {
		text = text[len(text)-maxLog:]
		text = text[strings.IndexByte(text, '\n')+1:]
	}
	if text = strings.TrimRight(text, "\n"); text == "" {
		return []string{}, nil
	}
	return strings.Split(text, "\n"), nil
}

// BackupRedacted is BackupStatus with secrets hidden: its errors and a drill's reason can quote
// Docker and containers.
func (m *Manager) BackupRedacted(stack string) (any, error) {
	st, err := m.BackupStatus(stack)
	if err != nil {
		return nil, err
	}
	const hidden = "It failed; a person can see why in the panel."
	for _, msg := range []*string{&st.Error, &st.CopyError, &st.FetchError} {
		if *msg != "" {
			*msg = hidden
		}
	}
	if st.Drill != nil && st.Drill.Reason != "" {
		d := *st.Drill
		d.Reason = hidden
		st.Drill = &d
	}
	return st, nil
}
