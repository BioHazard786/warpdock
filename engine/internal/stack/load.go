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
	f.read[filepath.Clean(name)] = b
	return b, nil
}

func (f *files) exists(name string) bool {
	if b, ok := f.proposed[name]; ok {
		return b != nil
	}
	_, err := f.root.Lstat(name)
	return err == nil
}

// FileName reports whether name is a file a deploy may write: one directly in the stack directory.
func FileName(name string) bool {
	return name != "" && name != "." && filepath.IsLocal(name) && !strings.ContainsRune(name, '/')
}

// loadWith loads the project as it would be with the proposed files written, without writing
// them, and returns every file it read.
func loadWith(ctx context.Context, stacksDir, name string, proposed map[string][]byte) (_ *types.Project, _ map[string][]byte, err error) {
	defer func() { // one odd compose file must not take the agent, and every other stack, down with it
		if r := recover(); r != nil {
			err = fmt.Errorf("stack %s: reading the compose file failed: %v", name, r)
		}
	}()
	if !policy.StackName.MatchString(name) {
		return nil, nil, fmt.Errorf("%q is not a stack name", name)
	}
	for f := range proposed {
		if !FileName(f) {
			return nil, nil, fmt.Errorf("%q: files go directly in the stack directory", f)
		}
	}
	dir := filepath.Join(stacksDir, name)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	src := &files{root: root, proposed: proposed, read: map[string][]byte{}}

	for _, f := range overrideFiles {
		if src.exists(f) {
			return nil, nil, fmt.Errorf("stack %s: %s is not supported; merge it into the compose file", name, f)
		}
	}
	file := ""
	for _, f := range composeFiles {
		if src.exists(f) {
			file = f
			break
		}
	}
	if file == "" {
		return nil, nil, fmt.Errorf("stack %s: %w", name, errNoCompose)
	}
	raw, err := src.ReadFile(file)
	if err != nil {
		return nil, nil, err
	}
	env := map[string]string{}
	if b, err := src.ReadFile(".env"); err == nil {
		if env, err = dotenv.UnmarshalBytesWithLookup(b, noLookup); err != nil {
			return nil, nil, fmt.Errorf(".env: %w", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}

	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", file, err)
	}
	if err := confine(src, doc, env); err != nil {
		return nil, nil, fmt.Errorf("stack %s: %w", name, err)
	}
	path := filepath.Join(dir, file)
	p, err := loader.LoadWithContext(ctx, types.ConfigDetails{
		WorkingDir:  dir,
		ConfigFiles: []types.ConfigFile{{Filename: path, Config: doc}},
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
			api.WorkingDirLabel: dir, api.ConfigFilesLabel: path, api.OneoffLabel: "False",
		}
		p.Services[svc] = s
	}
	return p.WithoutUnnecessaryResources(), src.read, nil
}

func noLookup(string) (string, bool) { return "", false }

// confine refuses what would read files beyond the compose file, and inlines env_file
// (read through root) into environment, so the loader itself opens nothing else.
//
// shortcut: include, extends from another file and label_file are refused outright; support them
// by reading those files through root too, when users ask.
func confine(root *files, doc map[string]any, env map[string]string) error {
	for _, k := range []string{"include", "models"} {
		if _, ok := doc[k]; ok {
			return fmt.Errorf("%s is not supported", k)
		}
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
