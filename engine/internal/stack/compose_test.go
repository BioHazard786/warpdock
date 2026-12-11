package stack

import (
	"testing"

	"github.com/moby/moby/client"
)

// Planning depends on setting Compose's unexported dry-run flag; an upgrade must not lose it.
func TestDryComposeFlag(t *testing.T) {
	c, err := client.New(client.WithHost("unix:///nonexistent.sock"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newDryCompose(c); err != nil {
		t.Fatal(err)
	}
}
