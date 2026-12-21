package stack

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Format numbers the layout of everything the agent keeps in DataDir (history and snapshots,
// updates, Git state, proposals, backup state, the event outbox). 1 is what v0.1 to v0.6 write:
// they only ever added optional fields, so an install from before the number existed is format 1.
// A change that older code could not read bumps it and adds an entry to upgrades.
const Format = 1

// upgrades[n] brings DataDir from format n+1 to n+2, in place, and must be safe to run again.
var upgrades []func(dataDir string) error

// CheckFormat runs at agent start, before anything else touches DataDir. State from a newer
// release is refused untouched, so a downgrade cannot corrupt what it does not understand.
func (m *Manager) CheckFormat() error {
	path := filepath.Join(m.DataDir, "format")
	found := Format // no file: a new DataDir, or one from before the number, which is format 1
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if found, err = strconv.Atoi(strings.TrimSpace(string(b))); err != nil || found < 1 {
			return fmt.Errorf("%s is not a format number: %q", path, strings.TrimSpace(string(b)))
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	if found > Format {
		return fmt.Errorf("%s holds data of format %d; this agent understands up to %d. Downgrading is not supported: run the release that wrote it, or restore a backup", m.DataDir, found, Format)
	}
	for n := found; n < Format; n++ {
		if err := upgrades[n-1](m.DataDir); err != nil {
			return fmt.Errorf("upgrading %s from format %d: %w", m.DataDir, n, err)
		}
	}
	if found == Format && err == nil {
		return nil
	}
	if err := os.MkdirAll(m.DataDir, 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(Format)+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
