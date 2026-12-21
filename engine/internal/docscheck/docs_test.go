// Package docscheck keeps the documentation honest: every link resolves, and the example
// policy.yaml and backup.yaml in it parse with the real loaders, so docs cannot drift from the
// config formats.
package docscheck

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/BioHazard786/warpdock/engine/internal/backup"
	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

const root = "../../.."

var (
	link    = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	heading = regexp.MustCompile(`^#{1,6} +(.*?) *$`)
	slugBad = regexp.MustCompile(`[^\p{L}\p{N} _-]`)
)

func docs(t *testing.T) []string {
	t.Helper()
	files := []string{"README.md", "SECURITY.md", "DEPLOY.md", "protocol/PROTOCOL.md"}
	more, _ := filepath.Glob(filepath.Join(root, "docs", "*.md"))
	for _, f := range more {
		rel, _ := filepath.Rel(root, f)
		files = append(files, rel)
	}
	review, _ := filepath.Glob(filepath.Join(root, "docs", "review", "*.md"))
	for _, f := range review {
		rel, _ := filepath.Rel(root, f)
		files = append(files, rel)
	}
	return files
}

// outside fenced code: the lines of a Markdown file that are prose.
func prose(b []byte) []string {
	var out []string
	fence := false
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "```") {
			fence = !fence
			continue
		}
		if !fence {
			out = append(out, l)
		}
	}
	return out
}

// anchors lists the anchors GitHub makes for a file's headings.
func anchors(b []byte) map[string]bool {
	seen := map[string]int{}
	out := map[string]bool{}
	for _, l := range prose(b) {
		m := heading.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		s := strings.ReplaceAll(slugBad.ReplaceAllString(strings.ToLower(m[1]), ""), " ", "-")
		if n := seen[s]; n > 0 {
			out[s+"-"+string(rune('0'+n))] = true
		} else {
			out[s] = true
		}
		seen[s]++
	}
	return out
}

func TestLinksResolve(t *testing.T) {
	for _, f := range docs(t) {
		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		for _, l := range prose(b) {
			for _, m := range link.FindAllStringSubmatch(l, -1) {
				target := m[1]
				if strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") {
					continue
				}
				path, anchor, _ := strings.Cut(target, "#")
				full := filepath.Join(root, filepath.Dir(f), path)
				if path == "" {
					full = filepath.Join(root, f)
				}
				fi, err := os.Stat(full)
				if err != nil {
					t.Errorf("%s links to %s, which does not exist", f, target)
					continue
				}
				if anchor == "" || fi.IsDir() || !strings.HasSuffix(full, ".md") {
					continue
				}
				tb, _ := os.ReadFile(full)
				if !anchors(tb)[anchor] {
					t.Errorf("%s links to %s, but that file has no such heading", f, target)
				}
			}
		}
	}
}

// yamlBlocks returns the ```yaml blocks of a file.
func yamlBlocks(b []byte) []string {
	var out []string
	var cur []string
	in := false
	for _, l := range strings.Split(string(b), "\n") {
		switch {
		case !in && l == "```yaml":
			in, cur = true, nil
		case in && strings.HasPrefix(l, "```"):
			in = false
			out = append(out, strings.Join(cur, "\n")+"\n")
		case in:
			cur = append(cur, l)
		}
	}
	return out
}

func TestExampleConfigsParse(t *testing.T) {
	for file, parse := range map[string]func([]byte) error{
		"docs/install.md": func(b []byte) error { _, err := policy.Parse(b); return err },
		"docs/backups.md": func(b []byte) error { _, err := backup.Parse(b); return err },
	} {
		b, err := os.ReadFile(filepath.Join(root, file))
		if err != nil {
			t.Fatal(err)
		}
		blocks := yamlBlocks(b)
		if len(blocks) == 0 {
			t.Errorf("%s has no yaml example to check", file)
		}
		for i, block := range blocks {
			if err := parse([]byte(block)); err != nil {
				t.Errorf("%s: example %d does not parse: %v", file, i+1, err)
			}
		}
	}
}
