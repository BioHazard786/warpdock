package stack

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/moby/moby/api/types/events"

	"github.com/BioHazard786/warpdock/engine/internal/proto"
)

func collect(m *Manager) *[]proto.Event {
	var got []proto.Event
	m.Notify = func(e proto.Event) { got = append(got, e) }
	return &got
}

func TestWatcherTellsOnceAboutTrouble(t *testing.T) {
	m := &Manager{Self: "warpdock", busy: map[string]bool{"busy": true}}
	got := collect(m)
	w := &watcher{unhealthy: map[string]bool{}, deaths: map[string][]time.Time{}, told: map[string]time.Time{}}
	ev := func(stack, id string, a events.Action) events.Message {
		return events.Message{Action: a, Actor: events.Actor{ID: id, Attributes: map[string]string{"com.docker.compose.project": stack, "name": id, "exitCode": "1"}}}
	}
	now := time.Now()
	for _, msg := range []events.Message{
		ev("web", "a", events.ActionHealthStatusUnhealthy),
		ev("web", "a", events.ActionHealthStatusUnhealthy), // still the same episode
		ev("web", "a", events.ActionHealthStatusHealthy),
		ev("web", "a", events.ActionHealthStatusUnhealthy), // a new one
		ev("busy", "b", events.ActionHealthStatusUnhealthy),
		ev("warpdock", "c", events.ActionHealthStatusUnhealthy),
		ev("", "d", events.ActionHealthStatusUnhealthy),
	} {
		m.seen(w, msg, now)
	}
	for i := range 6 { // three deaths tell; the next three within the quiet time do not
		m.seen(w, ev("web", "e", events.ActionDie), now.Add(time.Duration(i)*time.Second))
	}
	m.seen(w, ev("web", "f", events.ActionDie), now)
	m.seen(w, ev("web", "f", events.ActionDie), now.Add(crashWindow))
	m.seen(w, ev("web", "f", events.ActionDie), now.Add(2*crashWindow)) // too far apart
	if len(*got) != 3 || (*got)[0].Kind != "container.unhealthy" || (*got)[2].Kind != "container.crashing" || (*got)[2].Stack != "web" {
		t.Errorf("%+v", *got)
	}
	for _, id := range []string{"a", "e", "f"} {
		m.seen(w, ev("web", id, events.ActionDestroy), now)
	}
	m.seen(w, ev("busy", "b", events.ActionDestroy), now)
	if len(w.unhealthy)+len(w.deaths)+len(w.told) != 0 {
		t.Errorf("destroyed containers are still tracked: %v %v %v", w.unhealthy, w.deaths, w.told)
	}
}

func TestFinishTellsHowDeploysEnded(t *testing.T) {
	m := &Manager{StacksDir: t.TempDir(), DataDir: t.TempDir()}
	os.MkdirAll(filepath.Join(m.StacksDir, "web"), 0o755)
	got := collect(m)
	m.finish(&journal{ID: "1", Stack: "web", Trigger: "deploy", Reason: "app is unhealthy"}, "rolled-back")
	m.finish(&journal{ID: "2", Stack: "web", Trigger: "update", Pulled: map[string]string{"app": "sha256:bad"}, Reason: "x"}, "rolled-back")
	m.finish(&journal{ID: "3", Stack: "web", Trigger: "update", Pulled: map[string]string{"app": "sha256:good"}}, "deployed")
	m.finish(&journal{ID: "4", Stack: "web", Trigger: "deploy"}, "deployed")
	kinds := []string{}
	for _, e := range *got {
		kinds = append(kinds, e.Kind)
	}
	if len(kinds) != 3 || kinds[0] != "deploy.rolled-back" || kinds[1] != "update.rolled-back" || kinds[2] != "update.deployed" ||
		(*got)[0].Text != "A deploy of web was rolled back: app is unhealthy" || (*got)[1].Deploy != "2" {
		t.Errorf("%v %+v", kinds, *got)
	}
	if u, _ := m.UpdateState("web"); len(u.Held) != 1 || u.Held[0] != "sha256:bad" {
		t.Errorf("held: %v", u.Held)
	}
}
