package stack

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"github.com/compose-spec/compose-go/v2/types"
)

// Change is what a deploy does to one service. Environment values never appear, only names.
type Change struct {
	Service string   `json:"service"`
	Kind    string   `json:"kind"` // added, removed, changed
	Details []string `json:"details,omitempty"`
}

func diff(cur, next *types.Project) []Change {
	if cur == nil {
		cur = &types.Project{}
	}
	names := slices.Sorted(maps.Keys(next.Services))
	for n := range cur.Services {
		if _, ok := next.Services[n]; !ok {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	var out []Change
	for _, n := range names {
		a, inCur := cur.Services[n]
		b, inNext := next.Services[n]
		switch {
		case !inCur:
			out = append(out, Change{Service: n, Kind: "added"})
		case !inNext:
			out = append(out, Change{Service: n, Kind: "removed"})
		default:
			if d := serviceDiff(a, b, cur.WorkingDir, next.WorkingDir); len(d) > 0 {
				out = append(out, Change{Service: n, Kind: "changed", Details: d})
			}
		}
	}
	return out
}

func serviceDiff(a, b types.ServiceConfig, aDir, bDir string) []string {
	var d []string
	if a.Image != b.Image {
		d = append(d, fmt.Sprintf("image %s → %s", a.Image, b.Image))
	}
	for _, k := range slices.Sorted(maps.Keys(merge(a.Environment, b.Environment))) {
		va, ina := a.Environment[k]
		vb, inb := b.Environment[k]
		switch {
		case !ina:
			d = append(d, "env "+k+" added")
		case !inb:
			d = append(d, "env "+k+" removed")
		case (va == nil) != (vb == nil) || (va != nil && *va != *vb):
			d = append(d, "env "+k+" changed")
		}
	}
	d = append(d, setDiff("port", ports(a), ports(b))...)
	d = append(d, setDiff("mount", mounts(a, aDir), mounts(b, bDir))...)

	// Anything else: compare what is left once the fields above are blanked.
	a.Image, a.Environment, a.Ports, a.Volumes, a.CustomLabels = "", nil, nil, nil, nil
	b.Image, b.Environment, b.Ports, b.Volumes, b.CustomLabels = "", nil, nil, nil, nil
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) != string(jb) {
		d = append(d, "other settings changed")
	}
	return d
}

func merge(a, b types.MappingWithEquals) types.MappingWithEquals {
	m := maps.Clone(a)
	if m == nil {
		m = types.MappingWithEquals{}
	}
	maps.Copy(m, b)
	return m
}

func ports(s types.ServiceConfig) []string {
	var out []string
	for _, p := range s.Ports {
		host := p.Published
		if p.HostIP != "" {
			host = p.HostIP + ":" + host
		}
		out = append(out, fmt.Sprintf("%s:%d/%s", host, p.Target, p.Protocol))
	}
	return out
}

func mounts(s types.ServiceConfig, dir string) []string {
	var out []string
	for _, v := range s.Volumes {
		src := v.Source
		if rel, err := filepath.Rel(dir, src); err == nil && filepath.IsAbs(src) && filepath.IsLocal(rel) {
			src = "./" + rel
		}
		m := src + ":" + v.Target
		if v.ReadOnly {
			m += ":ro"
		}
		out = append(out, m)
	}
	return out
}

func setDiff(what string, a, b []string) []string {
	var d []string
	for _, x := range a {
		if !slices.Contains(b, x) {
			d = append(d, what+" "+x+" removed")
		}
	}
	for _, x := range b {
		if !slices.Contains(a, x) {
			d = append(d, what+" "+x+" added")
		}
	}
	return d
}
