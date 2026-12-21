package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

func TestOutsideDirsSnapshotLeavesAlone(t *testing.T) {
	tmp := t.TempDir()
	root, err := filepath.EvalSymlinks(tmp)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"stacks/other", "data", "srv/app/db", "srv/app/cache", "srv/shared/sub"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	at := func(p string) string { return filepath.Join(root, p) }
	os.WriteFile(at("srv/app/one.db"), nil, 0o644)
	os.Symlink(at("srv/app/db"), at("srv/app/link"))

	ok := outside{
		stack: "app", stacksDir: at("stacks"), dataDir: at("data"),
		allow: policy.Allow{Binds: []string{at("srv"), "/etc", "/var", "/home"}, SkipSnapshot: []string{at("srv/app/cache")}},
		binds: []policy.Bind{
			{Container: "app-db-1", Stack: "app", Source: at("srv/app/db")},
			{Container: "media-1", Stack: "media", Source: at("srv/shared")},
			{Container: "loose", Source: at("srv/loose")},
		},
		grantedToOther: func(p string) bool { return p == at("srv/app/theirs") },
		sees:           func(string) bool { return true },
	}
	if why := ok.skip(at("srv/app/db")); why != "" {
		t.Errorf("own granted folder: %s", why)
	}
	for path, want := range map[string]string{
		"/opt/elsewhere":          "does not grant",
		at("srv/app/cache"):       "skip_snapshot",
		at("srv/app"):             "skip_snapshot", // emptying it would take the skipped folder with it
		at("srv/shared"):          "media",
		at("srv/shared/sub"):      "media",
		at("srv/loose"):           "container loose",
		at("srv/app/theirs"):      "another stack",
		at("srv/app/one.db"):      "single file",
		at("srv/app/link"):        "symlink",
		at("srv/app/missing"):     "does not see",
		at("srv"):                 "skip_snapshot",
		"/etc":                    "system folder",
		"/etc/nginx":              "system folder",
		"/var":                    "system folder",
		"/var/run":                "system folder",
		"/var/lib/docker/volumes": "system folder",
		"/var/log/nginx":          "system folder",
		"/home/alice":             "home folder",
	} {
		if why := ok.skip(path); !contains(why, want) {
			t.Errorf("%s: %q, want %q", path, why, want)
		}
	}
	// The stacks root and the agent's own data are never touched, whatever is granted.
	all := ok
	all.allow = policy.Allow{Binds: []string{root}}
	all.binds = nil
	for _, p := range []string{root, at("stacks"), at("stacks/other"), at("data")} {
		if why := all.skip(p); !contains(why, "Warpdock") {
			t.Errorf("%s: %q", p, why)
		}
	}
	blind := ok
	blind.sees = func(string) bool { return false }
	if why := blind.skip(at("srv/app/db")); !contains(why, "mount it into the agent") {
		t.Errorf("unmounted: %q", why)
	}
}

func contains(s, sub string) bool { return sub != "" && strings.Contains(s, sub) }
