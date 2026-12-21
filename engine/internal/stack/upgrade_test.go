package stack

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The upgrade fixtures are what each earlier release's own agent wrote (tools/make-fixtures.sh):
// the agent's DataDir and the stacks directory, with one stack, "fxup", deployed twice.
const fixtureStack = "fxup"

// engine/testdata/upgrade, from this package.
const fixtureDir = "../../testdata/upgrade"

var tagMinor = regexp.MustCompile(`^v0\.(\d+)\.`)

// fixtureTags lists the releases that have fixtures. Adding a release's fixtures adds it here.
func fixtureTags(t *testing.T) []string {
	t.Helper()
	files, _ := filepath.Glob(fixtureDir + "/*.tar.gz")
	var tags []string
	for _, f := range files {
		tags = append(tags, strings.TrimSuffix(filepath.Base(f), ".tar.gz"))
	}
	if !slices.Contains(tags, "v0.1.0") || len(tags) < 5 {
		t.Fatalf("upgrade fixtures for v0.1.0 to v0.5.0 are missing (make them with tools/make-fixtures.sh): %v", tags)
	}
	return tags
}

// extract unpacks a fixture and returns the agent's DataDir and the stacks directory.
func extract(t *testing.T, tag string) (data, stacks string) {
	t.Helper()
	f, err := os.Open(filepath.Join(fixtureDir, tag+".tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if !filepath.IsLocal(h.Name) {
			t.Fatalf("fixture %s has a path outside itself: %s", tag, h.Name)
		}
		path := filepath.Join(dir, h.Name)
		switch h.Typeflag {
		case tar.TypeDir:
			os.MkdirAll(path, 0o755)
		case tar.TypeReg:
			os.MkdirAll(filepath.Dir(path), 0o755)
			out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, fs.FileMode(h.Mode)&0o777|0o600)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.Copy(out, tr); err != nil {
				t.Fatal(err)
			}
			out.Close()
		}
	}
	return filepath.Join(dir, "data"), filepath.Join(dir, "stacks")
}

// tree lists every path under dir with a hash of its content, to see what a start changed. A file
// rewritten with the same bytes is no change.
func tree(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		sum := ""
		if d.Type().IsRegular() {
			b, _ := os.ReadFile(p)
			sum = fmt.Sprintf("%x", sha256.Sum256(b))
		}
		out = append(out, rel+" "+sum)
		return nil
	})
	return out
}

func TestUpgradeFromEveryRelease(t *testing.T) {
	for _, tag := range fixtureTags(t) {
		t.Run(tag, func(t *testing.T) {
			minor, _ := strconv.Atoi(tagMinor.FindStringSubmatch(tag + ".")[1])
			data, stacks := extract(t, tag)
			m := &Manager{DataDir: data, StacksDir: stacks}
			before := tree(t, data)

			if err := m.CheckFormat(); err != nil {
				t.Fatal(err)
			}
			if b, _ := os.ReadFile(filepath.Join(data, "format")); strings.TrimSpace(string(b)) != strconv.Itoa(Format) {
				t.Errorf("format file is %q", b)
			}
			first := tree(t, data)
			if len(first) != len(before)+1 { // only the format file is new
				t.Errorf("the first start changed more than the format file:\nbefore %v\nafter  %v", before, first)
			}

			if minor >= 2 {
				all, err := m.History(fixtureStack)
				if err != nil {
					t.Fatalf("history: %v", err)
				}
				var h []Entry // the deploys: a backup is in the history too, from v0.5
				for _, e := range all {
					if e.Trigger != "backup" {
						h = append(h, e)
					}
				}
				if len(h) < 2 || h[0].Outcome != "deployed" || h[1].Outcome != "deployed" {
					t.Fatalf("history of the two deploys: %+v", h)
				}
				if len(h[0].Files) == 0 || !h[0].Data {
					t.Errorf("the second deploy lost its files or its data: %+v", h[0])
				}
				u, err := m.UpdateState(fixtureStack)
				if err != nil || u.Policy.Window != "02:00-04:00" {
					t.Errorf("update policy: %+v, %v", u, err)
				}
			}
			if minor >= 3 {
				if g, err := m.GitState(fixtureStack); err != nil || g != nil {
					t.Errorf("a plain stack reads as Git: %+v, %v", g, err)
				}
				if _, err := m.Proposals(fixtureStack); err != nil {
					t.Errorf("proposals: %v", err)
				}
			}
			if minor >= 4 {
				if ps, err := m.Proposals(fixtureStack); err != nil || len(ps) != 1 || ps[0].Source != "api" {
					t.Errorf("proposals: %+v, %v", ps, err)
				}
			}
			if minor >= 5 {
				h, _ := m.History(fixtureStack)
				if !slices.ContainsFunc(h, func(e Entry) bool { return e.Trigger == "backup" && e.Outcome == "backed-up" }) {
					t.Errorf("the backup is not in the history: %+v", h)
				}
				if _, err := m.BackupStatus(fixtureStack); err != nil {
					t.Errorf("backup status: %v", err)
				}
			}

			// Starting again, and everything above, changes nothing.
			if err := m.CheckFormat(); err != nil {
				t.Fatal(err)
			}
			if second := tree(t, data); !slices.Equal(first, second) {
				var changed []string
				for _, l := range append(slices.Clone(first), second...) {
					if slices.Contains(first, l) != slices.Contains(second, l) {
						changed = append(changed, l)
					}
				}
				t.Errorf("a second start or reading the state changed files: %v", changed)
			}
		})
	}
}
