package stack

import (
	"slices"
	"strings"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
)

func env(kv ...string) types.MappingWithEquals {
	m := types.MappingWithEquals{}
	for i := 0; i < len(kv); i += 2 {
		v := kv[i+1]
		m[kv[i]] = &v
	}
	return m
}

func TestDiff(t *testing.T) {
	cur := &types.Project{WorkingDir: "/stacks/app", Services: types.Services{
		"web": {Name: "web", Image: "busybox:1.36", Environment: env("A", "1", "B", "old-secret", "C", "3"),
			Ports:   []types.ServicePortConfig{{Published: "8080", Target: 80, Protocol: "tcp"}},
			Volumes: []types.ServiceVolumeConfig{{Type: "volume", Source: "data", Target: "/data"}}},
		"db":  {Name: "db", Image: "postgres:17"},
		"old": {Name: "old", Image: "busybox"},
	}}
	next := &types.Project{WorkingDir: "/stacks/app", Services: types.Services{
		"web": {Name: "web", Image: "busybox:1.37", Environment: env("A", "1", "B", "new-secret", "D", "4"), Command: types.ShellCommand{"sleep", "1"},
			Ports: []types.ServicePortConfig{{Published: "8081", Target: 80, Protocol: "tcp"}},
			Volumes: []types.ServiceVolumeConfig{{Type: "volume", Source: "data", Target: "/data"},
				{Type: "bind", Source: "/stacks/app/conf", Target: "/conf", ReadOnly: true}}},
		"db":  {Name: "db", Image: "postgres:17"},
		"new": {Name: "new", Image: "busybox"},
	}}
	got := diff(cur, next)
	want := []Change{
		{Service: "new", Kind: "added"},
		{Service: "old", Kind: "removed"},
		{Service: "web", Kind: "changed", Details: []string{
			"image busybox:1.36 → busybox:1.37",
			"env B changed", "env C removed", "env D added",
			"port 8080:80/tcp removed", "port 8081:80/tcp added",
			"mount ./conf:/conf:ro added",
			"other settings changed",
		}},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i].Service != want[i].Service || got[i].Kind != want[i].Kind || !slices.Equal(got[i].Details, want[i].Details) {
			t.Errorf("change %d:\n got %+v\nwant %+v", i, got[i], want[i])
		}
	}
	for _, c := range got {
		if strings.Contains(strings.Join(c.Details, " "), "secret") {
			t.Fatalf("an env value leaked into the plan: %v", c.Details)
		}
	}

	if d := diff(next, next); len(d) != 0 {
		t.Errorf("no change: %+v", d)
	}
	if d := diff(nil, next); len(d) != 3 || d[0].Kind != "added" {
		t.Errorf("new stack: %+v", d)
	}
}
