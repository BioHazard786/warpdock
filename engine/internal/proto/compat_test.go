package proto

import (
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestCompat(t *testing.T) {
	for _, c := range []struct{ agent, hub, want string }{
		{"v0.6.0", "v0.6.2", CompatOK},
		{"v0.5.0", "v0.6.0-rc1", CompatOK},
		{"v0.4.1", "v0.6.0", CompatBehind},
		{"v0.7.0", "v0.6.0", CompatAhead},
		{"v1.0.0", "v0.9.0", CompatAhead},
		{"v0.9.0", "v1.0.0", CompatBehind},
		{"v1.1.0", "v1.0.3", CompatAhead},
		{"dev", "v0.6.0", CompatUnknown},
		{"v0.6.0", "dev", CompatUnknown},
		{"", "v0.6.0", CompatUnknown},
		{"latest", "v0.6.0", CompatUnknown},
	} {
		if got := Compat(c.agent, c.hub); got != c.want {
			t.Errorf("Compat(%q, %q) = %s, want %s", c.agent, c.hub, got, c.want)
		}
	}
}

// PROTOCOL.md's method tables carry a Since column; it must say what Since says, so the doc and
// the code a panel decides by cannot drift.
func TestSinceMatchesProtocolDoc(t *testing.T) {
	doc, err := os.ReadFile("../../../protocol/PROTOCOL.md")
	if err != nil {
		t.Fatal(err)
	}
	row := regexp.MustCompile("(?m)^\\| ((?:`[a-z.]+`(?:, )?)+) \\| 0\\.(\\d) \\|")
	name := regexp.MustCompile("`([a-z.]+)`")
	seen := map[string]int{}
	for _, m := range row.FindAllStringSubmatch(string(doc), -1) {
		minor, _ := strconv.Atoi(m[2])
		for _, n := range name.FindAllStringSubmatch(m[1], -1) {
			seen[n[1]] = minor
		}
	}
	for method, minor := range Since {
		if got, ok := seen[method]; !ok {
			t.Errorf("%s is in proto.Since but not in PROTOCOL.md's tables", method)
		} else if got != minor {
			t.Errorf("%s: PROTOCOL.md says 0.%d, proto.Since says %d", method, got, minor)
		}
	}
	for method := range seen {
		if _, ok := Since[method]; !ok {
			t.Errorf("%s is in PROTOCOL.md's tables but not in proto.Since", method)
		}
	}
}

// An agent from before the field sends none; one that has it says protocol 1.
func TestHelloProtocol(t *testing.T) {
	old, _ := json.Marshal(Hello{Version: "v0.5.0"})
	if strings.Contains(string(old), "protocol") {
		t.Errorf("a hello without a protocol sends one: %s", old)
	}
	cur, _ := json.Marshal(Hello{Version: "v0.6.0", Protocol: Protocol})
	var got Hello
	if err := json.Unmarshal(cur, &got); err != nil || got.Protocol != 1 {
		t.Errorf("protocol %d, %v, from %s", got.Protocol, err, cur)
	}
}
