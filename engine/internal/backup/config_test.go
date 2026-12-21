package backup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const s3Config = `
destination:
  s3: { endpoint: s3.example.com, bucket: wd, access_key: AK, secret_key: SK }
password: correct horse battery
lock: 30d
stacks:
  media: { skip: true }
  db: { every: 6h }
`

func TestParse(t *testing.T) {
	c, err := Parse([]byte(s3Config))
	if err != nil {
		t.Fatal(err)
	}
	if c.Lock != 30*24*time.Hour || c.Window != "02:00-04:00" || c.Keep != (Keep{Daily: 7, Weekly: 4, Monthly: 6}) || c.DrillEvery != 0 {
		t.Errorf("%+v", c)
	}
	for stack, want := range map[string]time.Duration{"web": 24 * time.Hour, "db": 6 * time.Hour, "media": 0} {
		if got := c.Every(stack); got != want {
			t.Errorf("%s: every %s, want %s", stack, got, want)
		}
	}
	local, err := Parse([]byte("schedule: { window: '01:00-02:00', every: 48h }\ndrill: { every: 168h }\n"))
	if err != nil || local.Offsite() || local.Every("x") != 48*time.Hour || local.DrillEvery != 168*time.Hour {
		t.Errorf("local only: %+v, %v", local, err)
	}
}

func TestParseRefuses(t *testing.T) {
	folder := "password: correct horse battery\ndestination: { folder: /mnt/nas }\n"
	for name, c := range map[string]struct{ yaml, want string }{
		"typo":            {"pasword: x\n", "pasword"},
		"window":          {"schedule: { window: nightly }\n", "window"},
		"too often":       {"schedule: { every: 5m }\n", "1h"},
		"stack name":      {"stacks: { '../x': { skip: true } }\n", "stack name"},
		"no password":     {"destination: { folder: /mnt/nas }\n", "password"},
		"short password":  {"password: short\ndestination: { folder: /mnt/nas }\n", "12 characters"},
		"both":            {"password: correct horse battery\ndestination: { folder: /a, s3: { endpoint: e, bucket: b, access_key: a, secret_key: s } }\n", "not both"},
		"relative folder": {"password: correct horse battery\ndestination: { folder: nas }\n", "absolute"},
		"s3 without key":  {"password: correct horse battery\ndestination: { s3: { endpoint: e, bucket: b } }\n", "access_key"},
		"endpoint is url": {"password: correct horse battery\ndestination: { s3: { endpoint: 'https://e', bucket: b, access_key: a, secret_key: s } }\n", "without https://"},
		"folder lock":     {folder + "lock: 30d\n", "only S3"},
		"short lock":      {strings.Replace(s3Config, "30d", "12h", 1), "2d"},
		"lost keep":       {folder + "keep: { daily: -1 }\n", "keep"},
	} {
		if _, err := Parse([]byte(c.yaml)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an error about %q", name, err, c.want)
		}
	}
}

func TestLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backup.yaml")
	if c, err := Load(path); c != nil || err != nil {
		t.Fatalf("no file means backups are off: %v %v", c, err)
	}
	os.WriteFile(path, []byte(s3Config), 0o600)
	if _, err := Load(path); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0o644, 0o640, 0o602} {
		os.Chmod(path, mode)
		if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "chmod 600") {
			t.Errorf("%o: %v", mode, err)
		}
	}
}
