// Package stack runs one Compose project ("stack") per directory under the stacks root.
package stack

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/compose-spec/compose-go/v2/dotenv"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/compose/v5/pkg/api"
	"go.yaml.in/yaml/v4"

	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

// errNoCompose: the stack has no compose file (yet).
var errNoCompose = errors.New("no compose.yaml")

// errFirstDeploy: an undo of the deploy that created the stack.
var errFirstDeploy = errors.New("that was the stack's first deploy")

var composeFiles = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// overrideFiles are merged by the docker compose CLI. Ignoring one would silently drop its settings.
var overrideFiles = []string{"compose.override.yaml", "compose.override.yml", "docker-compose.override.yaml", "docker-compose.override.yml"}

// Load reads a stack's project using nothing from outside its directory: not the agent's
// environment, not files elsewhere, not remote includes. Every file is read through os.Root,
// so a symlink cannot point a read outside the stack, even one swapped in mid-load.
//
// Compose's own LoadProject is not used: it always interpolates from the process environment.
func Load(ctx context.Context, stacksDir, name string) (*types.Project, error) {
	p, _, err := loadWith(ctx, stacksDir, name, nil)
	return p, err
}

// files reads a stack's files through os.Root, with proposed contents taking the place of
// what is on disk, and remembers everything it read.
type files struct {
	root     *os.Root
	proposed map[string][]byte
	read     map[string][]byte
}

func (f *files) ReadFile(name string) ([]byte, error) {
	name = filepath.ToSlash(filepath.Clean(name)) // "./app.env" is the proposed "app.env"
	b, ok := f.proposed[name]
	if ok && b == nil { // the proposal deletes it
		return nil, fs.ErrNotExist
	}
	if !ok {
		var err error
		if b, err = f.root.ReadFile(name); err != nil {
			return nil, err
		}
	}
	f.read[name] = b
	return b, nil
}

func (f *files) exists(name string) bool {
	if b, ok := f.proposed[name]; ok {
		return b != nil
	}
	_, err := f.root.Lstat(name)
	return err == nil
}

// FileName reports whether name is a plain name, with no directory: a deploy ID, or a file
// directly in the stack directory.
func FileName(name string) bool {
	return name != "" && name != "." && filepath.IsLocal(name) && !strings.ContainsRune(name, '/')
}

const maxDepth = 5

// FilePath reports whether name is a file a deploy may write: a clean relative path inside the
// stack directory, at most maxDepth deep, outside .git and what rollbacks and undos set aside.
func FilePath(name string) bool {
	if !filepath.IsLocal(name) || strings.ContainsRune(name, '\\') {
		return false
	}
	parts := strings.Split(name, "/")
	if len(parts) > maxDepth {
		return false
	}
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || p == ".git" || setAside(p) {
			return false
		}
	}
	return true
}

// setAside: a directory a rollback or undo renamed out of the way (see setAside in deploy.go).
func setAside(name string) bool {
	return strings.HasPrefix(name, ".") && (strings.Contains(name, ".failed-") || strings.Contains(name, ".replaced-"))
}

// loadWith loads the project as it would be with the proposed files written, without writing
// them, and returns every file it read.
func loadWith(ctx context.Context, stacksDir, name string, proposed map[string][]byte) (*types.Project, map[string][]byte, error) {
	return loadDir(ctx, filepath.Join(stacksDir, name), name, proposed)
}

// loadDir is loadWith for a stack's files in dir, wherever that is (adopt reads them in place).
func loadDir(ctx context.Context, dir, name string, proposed map[string][]byte) (_ *types.Project, _ map[string][]byte, err error) {
	defer func() { // one odd compose file must not take the agent, and every other stack, down with it
		if r := recover(); r != nil {
			err = fmt.Errorf("stack %s: reading the compose file failed: %v", name, r)
		}
	}()
	if !policy.StackName.MatchString(name) {
		return nil, nil, fmt.Errorf("%q is not a stack name", name)
	}
	for f := range proposed {
		if !FilePath(f) {
			return nil, nil, fmt.Errorf("%q is not a file name inside the stack directory", f)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	src := &files{root: root, proposed: proposed, read: map[string][]byte{}}

	file, override := "", ""
	for _, f := range composeFiles {
		if src.exists(f) {
			file = f
			break
		}
	}
	if file == "" {
		return nil, nil, fmt.Errorf("stack %s: %w", name, errNoCompose)
	}
	for _, f := range overrideFiles {
		if !src.exists(f) {
			continue
		}
		if override != "" {
			return nil, nil, fmt.Errorf("stack %s: both %s and %s exist; keep one", name, override, f)
		}
		override = f
	}
	env := map[string]string{}
	if b, err := src.ReadFile(".env"); err == nil {
		if env, err = dotenv.UnmarshalBytesWithLookup(b, noLookup); err != nil {
			return nil, nil, fmt.Errorf(".env: %w", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}

	l := &loading{src: src, env: env, dir: dir, owner: map[string]string{}}
	for _, f := range []string{file, override} {
		if f == "" {
			continue
		}
		if err := l.add(f, nil, false); err != nil {
			return nil, nil, fmt.Errorf("stack %s: %w", name, err)
		}
	}
	var paths []string
	for _, c := range l.configs {
		paths = append(paths, c.Filename)
	}
	p, err := loader.LoadWithContext(ctx, types.ConfigDetails{
		WorkingDir:  dir,
		ConfigFiles: l.configs,
		Environment: env,
	}, func(o *loader.Options) {
		o.SetProjectName(name, true)
		for p := range strings.SplitSeq(env["COMPOSE_PROFILES"], ",") {
			if p = strings.TrimSpace(p); p != "" {
				o.Profiles = append(o.Profiles, p)
			}
		}
	})
	if err != nil {
		return nil, nil, err
	}
	// The labels `docker compose` sets, so stacks stay manageable from its CLI too.
	for svc, s := range p.Services {
		s.CustomLabels = map[string]string{
			api.ProjectLabel: name, api.ServiceLabel: svc, api.VersionLabel: api.ComposeVersion,
			api.WorkingDirLabel: dir, api.ConfigFilesLabel: strings.Join(paths, ","), api.OneoffLabel: "False",
		}
		p.Services[svc] = s
	}
	return p.WithoutUnnecessaryResources(), src.read, nil
}

func noLookup(string) (string, bool) { return "", false }

// loading collects a stack's compose files, includes inlined, in the order the loader merges them.
type loading struct {
	src     *files
	env     map[string]string
	dir     string
	configs []types.ConfigFile
	owner   map[string]string // "services.web" → the file that declares it
	added   map[string]bool
}

// resources are the top-level sections an include may not declare twice.
var resources = []string{"services", "volumes", "networks", "configs", "secrets"}

// add reads one compose file through root and appends it after the files it includes.
//
// Compose's own include reads files with os.ReadFile, past os.Root and the proposed contents, so
// includes are inlined here instead. A resource declared in two files is an error, as it is for
// include, so merging the files gives what include would.
//
// shortcut: only files directly in the stack directory may be included: the relative paths of a
// file in a subdirectory would need rebasing. Support that when users ask.
func (l *loading) add(name string, chain []string, included bool) error {
	if slices.Contains(chain, name) {
		return fmt.Errorf("include cycle: %s → %s", strings.Join(chain, " → "), name)
	}
	if l.added[name] {
		return nil
	}
	raw, err := l.src.ReadFile(name)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if doc == nil {
		doc = map[string]any{}
	}
	incs, err := includes(doc["include"])
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	delete(doc, "include")
	if err := confine(l.src, doc, l.env); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	for _, inc := range incs {
		if err := l.add(inc, append(chain, name), true); err != nil {
			return err
		}
	}
	for _, sec := range resources {
		m, _ := doc[sec].(map[string]any)
		for k := range m {
			key := sec + "." + k
			if prev, ok := l.owner[key]; ok && (included || strings.HasPrefix(prev, "+")) {
				return fmt.Errorf("%s %s is declared in both %s and %s", strings.TrimSuffix(sec, "s"), k, strings.TrimPrefix(prev, "+"), name)
			}
			if included {
				l.owner[key] = "+" + name // "+": from an include, so no other file may declare it
			} else {
				l.owner[key] = name
			}
		}
	}
	if l.added == nil {
		l.added = map[string]bool{}
	}
	l.added[name] = true
	l.configs = append(l.configs, types.ConfigFile{Filename: filepath.Join(l.dir, name), Config: doc})
	return nil
}

// includes lists the files an include section names: plain names in the stack directory only.
func includes(v any) ([]string, error) {
	if v == nil {
		return nil, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, errors.New("include must be a list")
	}
	var out []string
	for _, e := range list {
		path, _ := e.(string)
		if m, ok := e.(map[string]any); ok {
			for k := range m {
				if k != "path" {
					return nil, fmt.Errorf("include %s is not supported; list the file only", k)
				}
			}
			path, _ = m["path"].(string)
		}
		if !FileName(path) {
			return nil, fmt.Errorf("include %v: only files directly in the stack directory can be included", e)
		}
		out = append(out, path)
	}
	return out, nil
}

// confine refuses what would read files beyond the compose files, and inlines env_file
// (read through root) into environment, so the loader itself opens nothing else.
//
// shortcut: extends from another file and label_file are refused outright; support them by
// reading those files through root too, when users ask.
func confine(root *files, doc map[string]any, env map[string]string) error {
	if _, ok := doc["models"]; ok {
		return errors.New("models is not supported")
	}
	services, _ := doc["services"].(map[string]any)
	for name, v := range services {
		s, ok := v.(map[string]any)
		if !ok {
			continue // the loader reports it
		}
		for _, k := range []string{"build", "provider", "models", "label_file"} {
			if _, ok := s[k]; ok {
				return fmt.Errorf("service %s: %s is not supported", name, k)
			}
		}
		if ext, ok := s["extends"].(map[string]any); ok && ext["file"] != nil {
			return fmt.Errorf("service %s: extends from another file is not supported", name)
		}
		ef, ok := s["env_file"]
		if !ok {
			continue
		}
		vars, err := readEnvFiles(root, ef, env)
		if err != nil {
			return fmt.Errorf("service %s: %w", name, err)
		}
		merged := map[string]any{}
		for k, v := range vars {
			merged[k] = strings.ReplaceAll(v, "$", "$$") // already expanded; the loader must not expand again
		}
		switch e := s["environment"].(type) { // environment wins over env_file
		case map[string]any:
			maps.Copy(merged, e)
		case []any:
			for _, item := range e {
				k, v, set := strings.Cut(fmt.Sprint(item), "=")
				if set {
					merged[k] = v
				} else {
					merged[k] = nil
				}
			}
		}
		s["environment"] = merged
		delete(s, "env_file")
	}
	return nil
}

func readEnvFiles(root *files, ef any, env map[string]string) (map[string]string, error) {
	entries, ok := ef.([]any)
	if !ok {
		entries = []any{ef}
	}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	out := map[string]string{}
	for _, e := range entries {
		path, required := "", true
		switch v := e.(type) {
		case string:
			path = v
		case map[string]any:
			path, _ = v["path"].(string)
			if r, ok := v["required"].(bool); ok {
				required = r
			}
			if f, ok := v["format"]; ok && f != nil && f != "" {
				return nil, errors.New("env_file format is not supported")
			}
		}
		if path == "" || strings.Contains(path, "$") || filepath.IsAbs(path) {
			return nil, fmt.Errorf("env_file %q: use a plain path inside the stack directory", path)
		}
		b, err := root.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) && !required {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("env_file %s: %w", path, err)
		}
		vars, err := dotenv.UnmarshalBytesWithLookup(b, lookup)
		if err != nil {
			return nil, fmt.Errorf("env_file %s: %w", path, err)
		}
		maps.Copy(out, vars)
	}
	return out, nil
}
