// Package backup is scheduled and off-site backups: what /etc/warpdock/backup.yaml asks for, and
// the Kopia repository the copies go to. The panel cannot change any of it.
package backup

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

type S3 struct {
	Endpoint  string `yaml:"endpoint"` // host[:port]
	Bucket    string `yaml:"bucket"`
	Prefix    string `yaml:"prefix"`
	Region    string `yaml:"region"`
	AccessKey string `yaml:"access_key"`
	SecretKey string `yaml:"secret_key"`
	Insecure  bool   `yaml:"insecure"` // plain http, for a server on the same network
}

type Keep struct {
	Daily   int `yaml:"daily"`
	Weekly  int `yaml:"weekly"`
	Monthly int `yaml:"monthly"`
}

type StackConfig struct {
	Skip  bool   `yaml:"skip"`
	Every string `yaml:"every"`
	every time.Duration
}

// Config is a validated backup.yaml.
type Config struct {
	Window     string // "02:00-04:00", UTC: when backups that run daily or less often start
	S3         *S3
	Folder     string
	Password   string
	Host       string // what this host's copies are filed under; default: the Docker host's name
	Keep       Keep
	Lock       time.Duration // S3 Object Lock period; 0: no lock
	DrillEvery time.Duration // 0: drills only when asked

	every  time.Duration
	stacks map[string]StackConfig
}

// Offsite reports whether copies leave the snapshot directory for a repository.
func (c *Config) Offsite() bool { return c.S3 != nil || c.Folder != "" }

// Every is how often a stack is backed up; 0 means never.
func (c *Config) Every(stack string) time.Duration {
	s, ok := c.stacks[stack]
	switch {
	case s.Skip:
		return 0
	case ok && s.every > 0:
		return s.every
	}
	return c.every
}

type file struct {
	Schedule struct {
		Window string `yaml:"window"`
		Every  string `yaml:"every"`
	} `yaml:"schedule"`
	Stacks      map[string]StackConfig `yaml:"stacks"`
	Destination struct {
		S3     *S3    `yaml:"s3"`
		Folder string `yaml:"folder"`
	} `yaml:"destination"`
	Password string `yaml:"password"`
	Host     string `yaml:"host"`
	Keep     *Keep  `yaml:"keep"`
	Lock     string `yaml:"lock"`
	Drill    struct {
		Every string `yaml:"every"`
	} `yaml:"drill"`
}

// Load reads backup.yaml. No file means backups are off (nil, nil). It holds the repository
// password and bucket keys, so one that others can read or write is refused.
func Load(path string) (*Config, error) {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("backup: %w", err)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("backup: %s holds secrets and others can read or write it; run chmod 600 on it", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("backup: %w", err)
	}
	return Parse(b)
}

// Parse rejects unknown keys, so a typo never silently turns a protection off.
func Parse(b []byte) (*Config, error) {
	var f file
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("backup: %w", err)
	}
	c := &Config{Window: f.Schedule.Window, S3: f.Destination.S3, Folder: f.Destination.Folder,
		Password: f.Password, Host: f.Host, every: 24 * time.Hour, stacks: map[string]StackConfig{},
		Keep: Keep{Daily: 7, Weekly: 4, Monthly: 6}}
	if c.Window == "" {
		c.Window = "02:00-04:00"
	}
	if !validWindow(c.Window) {
		return nil, fmt.Errorf("backup: schedule.window %q: use HH:MM-HH:MM, in UTC", c.Window)
	}
	every := func(key, v string, to *time.Duration) error {
		if v == "" {
			return nil
		}
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Hour {
			return fmt.Errorf("backup: %s %q: use a duration of 1h or more, such as 24h", key, v)
		}
		*to = d
		return nil
	}
	if err := every("schedule.every", f.Schedule.Every, &c.every); err != nil {
		return nil, err
	}
	if err := every("drill.every", f.Drill.Every, &c.DrillEvery); err != nil {
		return nil, err
	}
	for name, s := range f.Stacks {
		if !policy.StackName.MatchString(name) {
			return nil, fmt.Errorf("backup: %q is not a stack name", name)
		}
		if err := every("stacks."+name+".every", s.Every, &s.every); err != nil {
			return nil, err
		}
		c.stacks[name] = s
	}
	if f.Keep != nil {
		c.Keep = *f.Keep
		if min(c.Keep.Daily, c.Keep.Weekly, c.Keep.Monthly) < 0 || c.Keep == (Keep{}) {
			return nil, errors.New("backup: keep needs daily, weekly or monthly above 0, and none below")
		}
	}
	if c.S3 != nil && c.Folder != "" {
		return nil, errors.New("backup: set destination.s3 or destination.folder, not both")
	}
	if c.Offsite() && len(c.Password) < 12 {
		return nil, errors.New("backup: password is what encrypts the copies; set one of at least 12 characters")
	}
	if c.Folder != "" && (!filepath.IsAbs(c.Folder) || filepath.Clean(c.Folder) != c.Folder) {
		return nil, fmt.Errorf("backup: destination.folder %q must be a clean absolute path", c.Folder)
	}
	if s := c.S3; s != nil {
		if s.Endpoint == "" || s.Bucket == "" || s.AccessKey == "" || s.SecretKey == "" {
			return nil, errors.New("backup: destination.s3 needs endpoint, bucket, access_key and secret_key")
		}
		if strings.Contains(s.Endpoint, "://") {
			return nil, errors.New("backup: write destination.s3.endpoint without https://; for plain http set insecure: true")
		}
	}
	if f.Lock != "" {
		if c.S3 == nil {
			return nil, errors.New("backup: lock is S3 Object Lock, so only S3 destinations can have one")
		}
		days, ok := strings.CutSuffix(f.Lock, "d")
		n, err := strconv.Atoi(days)
		// Kopia extends locks during its daily maintenance, which needs a day to spare.
		if !ok || err != nil || n < 2 {
			return nil, fmt.Errorf("backup: lock %q: use whole days, 2d or more, such as 30d", f.Lock)
		}
		c.Lock = time.Duration(n) * 24 * time.Hour
	}
	return c, nil
}

func validWindow(w string) bool {
	from, to, ok := strings.Cut(w, "-")
	_, err1 := time.Parse("15:04", from)
	_, err2 := time.Parse("15:04", to)
	return ok && err1 == nil && err2 == nil
}
