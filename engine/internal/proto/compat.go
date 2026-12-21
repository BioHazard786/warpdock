package proto

import (
	"strconv"
	"strings"
)

// Since is the release (minor, v0.N) that added each agent method. PROTOCOL.md's tables say the
// same and a test keeps them equal, so a panel can tell what an older agent lacks.
var Since = map[string]int{
	"inventory": 1, "host": 1, "files": 1, "plan": 1, "deploy": 1, "deploy.status": 1, "action": 1, "container": 1,
	"history": 2, "updates": 2, "updates.check": 2, "updates.pull": 2, "updates.policy": 2,
	"proposals": 3, "proposal": 3, "proposals.reject": 3, "git": 3, "git.link": 3, "git.check": 3, "git.unlink": 3, "hook": 3,
	"files.redacted": 4, "plan.redacted": 4, "proposals.redacted": 4, "proposal.redacted": 4, "history.redacted": 4,
	"deploy.redacted": 4, "proposals.create": 4, "logs.tail": 4,
	"backups": 5, "backups.redacted": 5, "backups.run": 5, "backups.copies": 5, "backups.fetch": 5, "drill": 5,
}

// How an agent's version stands against the hub's.
const (
	CompatOK      = "ok"      // the same minor release as the hub, or the one before
	CompatBehind  = "behind"  // older than that: some methods are missing
	CompatAhead   = "ahead"   // newer than the hub: update the hub first
	CompatUnknown = "unknown" // a dev build or a version that does not parse: treated as ok
)

// Compat says how an agent's version stands against the hub's. It only informs: a host is never
// refused for its version, because the agent is the only way to manage it.
func Compat(agent, hub string) string {
	am, an, ok1 := parseVersion(agent)
	hm, hn, ok2 := parseVersion(hub)
	if !ok1 || !ok2 {
		return CompatUnknown
	}
	switch {
	case am > hm || (am == hm && an > hn):
		return CompatAhead
	case am == hm && hn-an <= 1:
		return CompatOK
	}
	return CompatBehind
}

// parseVersion reads "v1.2.3", "1.2" or "v0.6.0-rc1" as major and minor.
func parseVersion(v string) (major, minor int, ok bool) {
	v = strings.TrimPrefix(v, "v")
	v, _, _ = strings.Cut(v, "-")
	v, _, _ = strings.Cut(v, "+")
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return 0, 0, false
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	return major, minor, err1 == nil && err2 == nil
}
