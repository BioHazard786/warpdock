package stack

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/compose/v5/pkg/api"
	"github.com/moby/moby/client"
	"go.yaml.in/yaml/v4"

	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

// Running is a Compose project on the host that Warpdock does not manage yet.
type Running struct {
	Project, WorkingDir, ConfigFiles string
	Containers                       int
}

// Unmanaged lists the Compose projects running on the host outside the stacks root.
func (m *Manager) Unmanaged(ctx context.Context) ([]Running, error) {
	c, err := m.Guard.Client("")
	if err != nil {
		return nil, err
	}
	defer c.Close()
	res, err := c.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: make(client.Filters).Add("label", api.ProjectLabel)})
	if err != nil {
		return nil, err
	}
	found := map[string]*Running{}
	for _, ct := range res.Items {
		name := ct.Labels[api.ProjectLabel]
		if name == m.Self || m.managed(name) {
			continue
		}
		if found[name] == nil {
			found[name] = &Running{Project: name, WorkingDir: ct.Labels[api.WorkingDirLabel], ConfigFiles: ct.Labels[api.ConfigFilesLabel]}
		}
		found[name].Containers++
	}
	out := []Running{}
	for _, name := range slices.Sorted(maps.Keys(found)) {
		out = append(out, *found[name])
	}
	return out, nil
}

// Adopt copies a Compose project's files from dir into the stacks root, keeping its name so its
// volumes carry over and its data where it is, then plans it and prints the plan and the
// policy.yaml lines it needs. It never deploys and never changes dir.
func (m *Manager) Adopt(ctx context.Context, project, dir string, out io.Writer) error {
	if err := m.adoptFiles(project, dir); err != nil {
		return err
	}
	fmt.Fprintf(out, "Copied the stack's files to %s. %s is left as it was.\n\n", filepath.Join(m.StacksDir, project), dir)
	p, err := m.Plan(ctx, project, nil)
	if err != nil {
		return fmt.Errorf("planning: %w", err)
	}
	if len(p.Recreate)+len(p.Remove) == 0 {
		fmt.Fprintln(out, "Plan: nothing to recreate. The first deploy from the panel takes the stack over as it runs.")
	} else {
		fmt.Fprintf(out, "Plan: the first deploy recreates %s and removes %s:\n", orNone(p.Recreate), orNone(p.Remove))
		for _, c := range p.Changes {
			fmt.Fprintf(out, "  %s: %s\n", c.Service, strings.Join(c.Details, "; "))
		}
	}
	adopted, err := Load(ctx, m.StacksDir, project)
	if err != nil {
		return err
	}
	if kept := unsnapshotted(adopted, filepath.Join(m.StacksDir, project)); len(kept) > 0 {
		fmt.Fprintf(out, "\nOutside the stack directory: %s. A rollback or undo includes such a folder once policy.yaml grants it (below), "+
			"no other stack uses it and the agent sees it at the same path; if the agent runs in a container, add it to its volumes (%s:%s). "+
			"The plan lists any folder left out, and why. Back those up yourself.\n", strings.Join(kept, ", "), kept[0], kept[0])
	}
	// The plan checks only containers it creates; the policy must allow them all for later deploys.
	vs, err := m.policyViolations(ctx, project)
	if err != nil {
		return fmt.Errorf("checking the policy: %w", err)
	}
	block, refused := policyBlock(project, vs)
	if block != "" {
		fmt.Fprintf(out, "\nThe host's policy refuses some of it. To allow it, add this to the policy (merge it with any stacks: section there):\n\n%s", block)
	}
	for _, v := range refused {
		fmt.Fprintf(out, "\nRefused, and no policy line allows it: %s (service %s). Change the compose file.\n", v.Detail, v.Service)
	}
	if block != "" {
		fmt.Fprintln(out, "\nRestart the agent after editing the policy.")
	}
	return nil
}

// policyViolations is what the policy says of each of the stack's containers, as if created anew.
func (m *Manager) policyViolations(ctx context.Context, stack string) ([]Violation, error) {
	st, err := m.open(ctx, stack, nil)
	if err != nil {
		return nil, err
	}
	defer st.c.Close()
	pc, err := newPlanClient(st.c, st.cli, m.Guard.Check(stack))
	if err != nil {
		return nil, err
	}
	dry, err := newDryCompose(pc)
	if err != nil {
		return nil, err
	}
	o := upOptions(st.next)
	o.Create.Recreate = api.RecreateForce
	if err := dry.Up(ctx, st.next, o); err != nil {
		return nil, err
	}
	return pc.violations, nil
}

// unsnapshotted is what the stack can write to outside dir, its directory: snapshots skip it.
func unsnapshotted(p *types.Project, dir string) []string {
	var out []string
	for _, s := range p.Services {
		for _, v := range s.Volumes {
			if v.Type != types.VolumeTypeBind || v.ReadOnly {
				continue
			}
			if rel, err := filepath.Rel(dir, v.Source); err != nil || !filepath.IsLocal(rel) {
				out = append(out, v.Source)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func orNone(s []string) string {
	if len(s) == 0 {
		return "nothing"
	}
	return strings.Join(s, ", ")
}

// adoptFiles copies the files Compose reads for the project in dir, with each bind mount of a
// path in dir rewritten to that absolute path, so the containers' configuration stays the same.
func (m *Manager) adoptFiles(project, dir string) (err error) {
	if !policy.StackName.MatchString(project) {
		return fmt.Errorf("%q is not a stack name: lowercase letters, digits, - and _", project)
	}
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("%s: give the directory's absolute path", dir)
	}
	dir = filepath.Clean(dir)
	ctx := context.Background()
	orig, read, err := loadDir(ctx, dir, project, nil)
	if err != nil {
		return err
	}
	files := map[string][]byte{}
	for name, b := range read {
		if b, err = rebind(name, b, dir); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		files[name] = b
	}
	target := filepath.Join(m.StacksDir, project)
	if err := os.Mkdir(target, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s exists already: Warpdock manages a stack of that name", target)
		}
		return err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(target)
		}
	}()
	root, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := writeFile(root, name, files[name]); err != nil {
			return err
		}
	}
	adopted, err := Load(ctx, m.StacksDir, project)
	if err != nil {
		return err
	}
	for name, s := range orig.Services {
		if was, now := bindSources(s), bindSources(adopted.Services[name]); !slices.Equal(was, now) {
			return fmt.Errorf("service %s would mount %v instead of %v: write the paths of its bind mounts as plain relative or absolute paths, not through variables", name, now, was)
		}
	}
	return nil
}

func bindSources(s types.ServiceConfig) []string {
	var out []string
	for _, v := range s.Volumes {
		if v.Type == types.VolumeTypeBind {
			out = append(out, v.Source)
		}
	}
	slices.Sort(out)
	return out
}

// rebind rewrites the relative bind sources of a compose file's services (./data:/data) to
// absolute paths under dir. Other files, and compose files without any, are returned as they are.
func rebind(name string, b []byte, dir string) ([]byte, error) {
	if ext := filepath.Ext(name); ext != ".yaml" && ext != ".yml" {
		return b, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	changed := false
	abs := func(n *yaml.Node, src string) {
		if src == "." || src == ".." || strings.HasPrefix(src, "./") || strings.HasPrefix(src, "../") {
			n.Value = filepath.Join(dir, src) + n.Value[len(src):]
			changed = true
		}
	}
	for _, svc := range mapValues(lookup(root(&doc), "services")) {
		for _, v := range seqItems(lookup(svc, "volumes")) {
			switch v.Kind {
			case yaml.ScalarNode:
				src, _, _ := strings.Cut(v.Value, ":")
				abs(v, src)
			case yaml.MappingNode:
				if s := lookup(v, "source"); s != nil && s.Kind == yaml.ScalarNode && cmp.Or(scalar(lookup(v, "type")), "bind") == "bind" {
					abs(s, s.Value)
				}
			}
		}
	}
	if !changed {
		return b, nil
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), enc.Close()
}

func root(doc *yaml.Node) *yaml.Node {
	if doc.Kind == yaml.DocumentNode && len(doc.Content) == 1 {
		return doc.Content[0]
	}
	return nil
}

func lookup(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func mapValues(n *yaml.Node) []*yaml.Node {
	var out []*yaml.Node
	if n != nil && n.Kind == yaml.MappingNode {
		for i := 1; i < len(n.Content); i += 2 {
			out = append(out, n.Content[i])
		}
	}
	return out
}

func seqItems(n *yaml.Node) []*yaml.Node {
	if n == nil || n.Kind != yaml.SequenceNode {
		return nil
	}
	return n.Content
}

func scalar(n *yaml.Node) string {
	if n == nil {
		return ""
	}
	return n.Value
}

// policyBlock turns violations into the stacks: section of policy.yaml that allows them, list
// keys merged; refused are those no line allows.
func policyBlock(stack string, vs []Violation) (block string, refused []Violation) {
	lists, flags := map[string][]string{}, map[string]string{}
	for _, v := range vs {
		key, val, ok := strings.Cut(v.Allow, ": ")
		switch {
		case !ok:
			refused = append(refused, v)
		case strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]"):
			if item := val[1 : len(val)-1]; !slices.Contains(lists[key], item) {
				lists[key] = append(lists[key], item)
			}
		default:
			flags[key] = val
		}
	}
	if len(lists)+len(flags) == 0 {
		return "", refused
	}
	lines := []string{}
	for k, items := range lists {
		lines = append(lines, k+": ["+strings.Join(items, ", ")+"]")
	}
	for k, v := range flags {
		lines = append(lines, k+": "+v)
	}
	slices.Sort(lines)
	return "stacks:\n  " + stack + ":\n    " + strings.Join(lines, "\n    ") + "\n", refused
}
