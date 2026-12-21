package stack

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/moby/moby/api/types/events"
	"github.com/moby/moby/client"

	"github.com/BioHazard786/warpdock/engine/internal/policy"
	"github.com/BioHazard786/warpdock/engine/internal/proto"
)

// notify hands an event to whoever listens (the agent's outbox); it never blocks a deploy.
func (m *Manager) notify(kind, stack, deploy, format string, args ...any) {
	if m.Notify == nil {
		return
	}
	m.Notify(proto.Event{Kind: kind, Stack: stack, Deploy: deploy, Text: fmt.Sprintf(format, args...), At: time.Now().UTC()})
}

const (
	crashWindow = 5 * time.Minute // this many deaths within it: crashing
	crashDeaths = 3
	crashQuiet  = 30 * time.Minute // told once per container per this long
)

// Watch tells about stack containers that turn unhealthy or keep restarting, until ctx ends.
// A stack being deployed is left to its health gate.
func (m *Manager) Watch(ctx context.Context) {
	w := &watcher{unhealthy: map[string]bool{}, deaths: map[string][]time.Time{}, told: map[string]time.Time{}}
	for ctx.Err() == nil {
		if err := m.watch(ctx, w); err != nil && ctx.Err() == nil {
			m.log().Warn("watching containers", "error", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

type watcher struct {
	unhealthy map[string]bool
	deaths    map[string][]time.Time
	told      map[string]time.Time
}

func (m *Manager) watch(ctx context.Context, w *watcher) error {
	c, err := m.Guard.Client("")
	if err != nil {
		return err
	}
	defer c.Close()
	res := c.Events(ctx, client.EventsListOptions{Filters: make(client.Filters).Add("type", "container").
		Add("event", string(events.ActionDie)).Add("event", string(events.ActionHealthStatusUnhealthy)).Add("event", string(events.ActionHealthStatusHealthy)).Add("event", string(events.ActionDestroy))})
	for {
		select {
		case msg := <-res.Messages:
			m.seen(w, msg, time.Now())
		case err := <-res.Err:
			return err
		}
	}
}

func (m *Manager) seen(w *watcher, msg events.Message, now time.Time) {
	stack, name := msg.Actor.Attributes[policy.ProjectLabel], msg.Actor.Attributes["name"]
	if stack == "" || stack == m.Self || isDrill(stack) {
		return
	}
	m.mu.Lock()
	busy := m.busy[stack]
	m.mu.Unlock()
	switch msg.Action {
	case events.ActionDestroy: // every deploy makes new IDs: forget the old ones, or the maps only grow
		delete(w.unhealthy, msg.Actor.ID)
		delete(w.deaths, msg.Actor.ID)
		delete(w.told, msg.Actor.ID)
	case events.ActionHealthStatusHealthy:
		delete(w.unhealthy, msg.Actor.ID)
	case events.ActionHealthStatusUnhealthy:
		if !w.unhealthy[msg.Actor.ID] && !busy {
			m.notify("container.unhealthy", stack, "", "%s turned unhealthy", name)
		}
		w.unhealthy[msg.Actor.ID] = true
	case events.ActionDie:
		recent := []time.Time{now}
		for _, t := range w.deaths[msg.Actor.ID] {
			if now.Sub(t) < crashWindow {
				recent = append(recent, t)
			}
		}
		w.deaths[msg.Actor.ID] = recent
		if len(recent) >= crashDeaths && now.Sub(w.told[msg.Actor.ID]) > crashQuiet && !busy {
			w.told[msg.Actor.ID] = now
			code := msg.Actor.Attributes["exitCode"]
			m.notify("container.crashing", stack, "", "%s keeps restarting: it stopped %d times in %s (last exit code %s)", name, len(recent), crashWindow, strings.TrimSpace(code))
		}
	}
}
