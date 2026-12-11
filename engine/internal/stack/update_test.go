package stack

import (
	"testing"
	"time"
)

func TestWindow(t *testing.T) {
	at := func(hm string) time.Time { v, _ := time.Parse("15:04", hm); return v }
	for _, c := range []struct {
		window, at string
		in         bool
	}{
		{"03:00-05:00", "03:00", true},
		{"03:00-05:00", "04:59", true},
		{"03:00-05:00", "05:00", false},
		{"03:00-05:00", "02:59", false},
		{"23:00-01:00", "23:30", true},
		{"23:00-01:00", "00:30", true},
		{"23:00-01:00", "01:30", false},
		{"3-5", "04:00", false},
		{"25:00-26:00", "01:00", false},
	} {
		if got := inWindow(c.window, at(c.at)); got != c.in {
			t.Errorf("%s at %s: %v", c.window, c.at, got)
		}
	}
}

func TestUpdatePolicy(t *testing.T) {
	m := &Manager{StacksDir: t.TempDir(), DataDir: t.TempDir()}
	u, err := m.UpdateState("app")
	if err != nil || u.Policy != defaultPolicy || u.Updates == nil || u.Held == nil {
		t.Fatalf("default: %+v %v", u, err)
	}
	if _, err := m.SetUpdatePolicy("app", UpdatePolicy{Window: "03:00-05:00", MinAge: "48h"}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []UpdatePolicy{
		{Window: "3am", MinAge: "1h"},
		{Window: "03:00-05:00", MinAge: "a week"},
		{Window: "03:00-05:00", MinAge: "-1h"},
		{Auto: true, Window: "03:00-05:00", MinAge: "1h"}, // the stack is not managed here
	} {
		if _, err := m.SetUpdatePolicy("app", p); err == nil {
			t.Errorf("%+v accepted", p)
		}
	}
	m.hold("app", map[string]string{"x": "sha256:bad"})
	m.changeUpdates("app", func(u *Updates) { u.Updates = []Update{{Service: "x", Latest: "sha256:bad"}} })
	if u, _ := m.UpdateState("app"); u.Policy.MinAge != "48h" || !u.Updates[0].Held {
		t.Errorf("%+v", u)
	}
	if _, err := m.UpdateState("../app"); err == nil {
		t.Error("bad name accepted")
	}
}

func TestAddDetail(t *testing.T) {
	cs := addDetail([]Change{{Service: "b", Kind: "changed"}}, "b", "x")
	cs = addDetail(cs, "a", "y")
	if len(cs) != 2 || cs[0].Service != "a" || cs[1].Details[0] != "x" {
		t.Errorf("%+v", cs)
	}
}
