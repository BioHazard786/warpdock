package backup

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/kopia/kopia/fs/localfs"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/repo/blob"
	"github.com/kopia/kopia/repo/blob/filesystem"
	"github.com/kopia/kopia/repo/blob/s3"
	"github.com/kopia/kopia/repo/compression"
	"github.com/kopia/kopia/repo/content"
	"github.com/kopia/kopia/repo/maintenance"
	"github.com/kopia/kopia/repo/manifest"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
	"github.com/kopia/kopia/snapshot/restore"
	"github.com/kopia/kopia/snapshot/snapshotfs"
	"github.com/kopia/kopia/snapshot/snapshotmaintenance"
	"github.com/kopia/kopia/snapshot/upload"
)

// Copy is one snapshot of a stack in the repository.
type Copy struct {
	Key     string    `json:"key"` // what Fetch takes
	Host    string    `json:"host"`
	Stack   string    `json:"stack"`
	ID      string    `json:"id"`      // the snapshot's ID on the host that took it
	Trigger string    `json:"trigger"` // backup, or the kind of deploy it was taken before
	Taken   time.Time `json:"taken"`
	Bytes   int64     `json:"bytes"`
}

const (
	userName = "warpdock"
	tagID    = "tag:id"
	tagKind  = "tag:trigger"
	tagTaken = "tag:taken"
	// A host that has not run maintenance for this long is taken to be gone, and another takes
	// over: maintenance is what extends the object locks.
	takeOverAfter = 72 * time.Hour
)

// Store is the Kopia repository backup.yaml names. It is opened for each operation, so nothing
// of it stays in memory between backups.
type Store struct {
	cfg  *Config
	dir  string // connection config and cache
	host string
	at   time.Time // not zero: the bucket as it was then, read-only
	mu   sync.Mutex
}

func NewStore(cfg *Config, dir, host string) *Store {
	if cfg.Host != "" {
		host = cfg.Host
	}
	return &Store{cfg: cfg, dir: dir, host: host}
}

// AsOf reads the repository as it was at t, from the bucket's object versions: how copies are
// reached after someone with the bucket key deleted or overwrote them.
func (s *Store) AsOf(t time.Time) *Store {
	return &Store{cfg: s.cfg, dir: s.dir, host: s.host, at: t}
}

var errEmpty = errors.New("no repository yet")

func (s *Store) storage(ctx context.Context) (blob.Storage, error) {
	if s.cfg.Folder != "" {
		if !s.at.IsZero() {
			return nil, errors.New("only an S3 bucket with versioning can be read as it was at an earlier time")
		}
		// Never created: a NAS that is not mounted would otherwise become a backup on the local disk.
		if fi, err := os.Stat(s.cfg.Folder); err != nil || !fi.IsDir() {
			return nil, fmt.Errorf("the backup folder %s does not exist; is the disk mounted?", s.cfg.Folder)
		}
		return filesystem.New(ctx, &filesystem.Options{Path: s.cfg.Folder}, false)
	}
	o := &s3.Options{BucketName: s.cfg.S3.Bucket, Prefix: s.cfg.S3.Prefix, Endpoint: s.cfg.S3.Endpoint, Region: s.cfg.S3.Region,
		DoNotUseTLS: s.cfg.S3.Insecure, AccessKeyID: s.cfg.S3.AccessKey, SecretAccessKey: s.cfg.S3.SecretKey}
	if !s.at.IsZero() {
		t := s.at
		o.PointInTime = &t
	}
	return s3.New(ctx, o, false)
}

// open connects to the repository. With create it makes one where there is none; without, a
// destination that has none answers errEmpty.
func (s *Store) open(ctx context.Context, create bool) (repo.Repository, error) {
	st, err := s.storage(ctx)
	if err != nil {
		return nil, err
	}
	defer st.Close(ctx)
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, err
	}
	name := "repository.config"
	if !s.at.IsZero() {
		name = "earlier.config"
	}
	file := filepath.Join(s.dir, name)
	cache := filepath.Join(s.dir, "cache")
	if !s.at.IsZero() {
		cache = filepath.Join(s.dir, "cache-earlier") // what is cached now is not what was there then
		os.RemoveAll(cache)
	}
	connect := func() error {
		return repo.Connect(ctx, file, st, s.cfg.Password, &repo.ConnectOptions{
			ClientOptions:  repo.ClientOptions{Hostname: s.host, Username: userName, ReadOnly: !s.at.IsZero()},
			CachingOptions: content.CachingOptions{CacheDirectory: cache, ContentCacheSizeBytes: 256 << 20, MetadataCacheSizeBytes: 256 << 20},
		})
	}
	err = connect()
	fresh := false
	if errors.Is(err, repo.ErrRepositoryNotInitialized) {
		if !create {
			return nil, errEmpty
		}
		opt := &repo.NewRepositoryOptions{}
		if s.cfg.Lock > 0 {
			opt.RetentionMode, opt.RetentionPeriod = blob.Compliance, s.cfg.Lock
		}
		if err = repo.Initialize(ctx, st, opt, s.cfg.Password); err == nil || errors.Is(err, repo.ErrAlreadyInitialized) {
			fresh, err = err == nil, connect()
		}
	}
	if errors.Is(err, repo.ErrInvalidPassword) {
		return nil, errors.New("the password in backup.yaml does not open the backup repository")
	}
	if err != nil {
		return nil, fmt.Errorf("opening the backup repository: %w", err)
	}
	rep, err := repo.Open(ctx, file, s.cfg.Password, nil)
	if err != nil {
		return nil, fmt.Errorf("opening the backup repository: %w", err)
	}
	if fresh {
		if err := s.params(ctx, rep, func(p *maintenance.Params, me string) {
			p.Owner, p.ExtendObjectLocks = me, s.cfg.Lock > 0
			p.FullCycle.Interval = 24 * time.Hour
		}); err != nil {
			rep.Close(ctx)
			return nil, err
		}
	}
	return rep, nil
}

func (s *Store) params(ctx context.Context, rep repo.Repository, change func(p *maintenance.Params, me string)) error {
	return repo.DirectWriteSession(ctx, rep.(repo.DirectRepository), repo.WriteSessionOptions{Purpose: "warpdock"}, func(ctx context.Context, w repo.DirectRepositoryWriter) error {
		p, err := maintenance.GetParams(ctx, w)
		if err != nil {
			return err
		}
		change(p, w.ClientOptions().UsernameAtHost())
		return maintenance.SetParams(ctx, w, p)
	})
}

func (s *Store) source(stack string) snapshot.SourceInfo {
	return snapshot.SourceInfo{Host: s.host, UserName: userName, Path: "/" + stack}
}

// Put uploads the snapshot directory dir as a copy of the stack. One already there is left as it is.
func (s *Store) Put(ctx context.Context, stack, id, trigger string, taken time.Time, dir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep, err := s.open(ctx, true)
	if err != nil {
		return err
	}
	defer rep.Close(ctx)
	si := s.source(stack)
	return repo.WriteSession(ctx, rep, repo.WriteSessionOptions{Purpose: "warpdock backup"}, func(ctx context.Context, w repo.RepositoryWriter) error {
		had, err := snapshot.ListSnapshots(ctx, w, si)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(had, func(m *snapshot.Manifest) bool { return m.Tags[tagID] == id && m.IncompleteReason == "" }) {
			return nil
		}
		keep := func(n int) *policy.OptionalInt { v := policy.OptionalInt(n); return &v }
		err = policy.SetPolicy(ctx, w, si, &policy.Policy{
			CompressionPolicy: policy.CompressionPolicy{CompressorName: compression.Name("zstd-fastest")},
			RetentionPolicy: policy.RetentionPolicy{KeepLatest: keep(5), KeepHourly: keep(0), KeepAnnual: keep(0),
				KeepDaily: keep(s.cfg.Keep.Daily), KeepWeekly: keep(s.cfg.Keep.Weekly), KeepMonthly: keep(s.cfg.Keep.Monthly)},
		})
		if err != nil {
			return err
		}
		tree, err := policy.TreeForSource(ctx, w, si)
		if err != nil {
			return err
		}
		entry, err := localfs.NewEntry(dir)
		if err != nil {
			return err
		}
		u := upload.NewUploader(w)
		u.DisableIgnoreRules = true // a .kopiaignore among the stack's files must not leave anything out
		man, err := u.Upload(ctx, entry, tree, si, had...)
		if err != nil {
			return err
		}
		if man.IncompleteReason != "" {
			return fmt.Errorf("the upload did not finish: %s", man.IncompleteReason)
		}
		if sum := man.RootEntry.DirSummary; sum != nil && sum.FatalErrorCount+sum.IgnoredErrorCount > 0 {
			return fmt.Errorf("%d files of the snapshot could not be read", sum.FatalErrorCount+sum.IgnoredErrorCount)
		}
		man.Tags = map[string]string{tagID: id, tagKind: trigger, tagTaken: taken.UTC().Format(time.RFC3339Nano)}
		if _, err := snapshot.SaveSnapshot(ctx, w, man); err != nil {
			return err
		}
		_, err = policy.ApplyRetentionPolicy(ctx, w, si, true)
		return err
	})
}

// List is the copies of a stack, from every host that uses the repository, newest first.
func (s *Store) List(ctx context.Context, stack string) ([]Copy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep, err := s.open(ctx, false)
	if errors.Is(err, errEmpty) {
		return []Copy{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer rep.Close(ctx)
	ids, err := snapshot.ListSnapshotManifests(ctx, rep, nil, nil)
	if err != nil {
		return nil, err
	}
	mans, err := snapshot.LoadSnapshots(ctx, rep, ids)
	if err != nil {
		return nil, err
	}
	out := []Copy{}
	for _, m := range mans {
		if c, ok := asCopy(m, stack); ok {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b Copy) int { return b.Taken.Compare(a.Taken) })
	return out, nil
}

func asCopy(m *snapshot.Manifest, stack string) (Copy, bool) {
	if m.Source.UserName != userName || m.Source.Path != "/"+stack || m.IncompleteReason != "" || m.Tags[tagID] == "" {
		return Copy{}, false
	}
	c := Copy{Key: string(m.ID), Host: m.Source.Host, Stack: stack, ID: m.Tags[tagID], Trigger: m.Tags[tagKind], Taken: m.StartTime.ToTime().UTC()}
	if t, err := time.Parse(time.RFC3339, m.Tags[tagTaken]); err == nil {
		c.Taken = t
	}
	if m.RootEntry != nil && m.RootEntry.DirSummary != nil {
		c.Bytes = m.RootEntry.DirSummary.TotalFileSize
	}
	return c, true
}

// Fetch downloads the copy key of a stack into dest, which appears only once it is complete.
func (s *Store) Fetch(ctx context.Context, stack, key, dest string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep, err := s.open(ctx, false)
	if err != nil {
		return err
	}
	defer rep.Close(ctx)
	man, err := snapshot.LoadSnapshot(ctx, rep, manifest.ID(key))
	if err != nil {
		return fmt.Errorf("no copy %s in the backup repository: %w", key, err)
	}
	if _, ok := asCopy(man, stack); !ok {
		return fmt.Errorf("copy %s is not a copy of stack %s", key, stack)
	}
	root, err := snapshotfs.SnapshotRoot(rep, man)
	if err != nil {
		return err
	}
	tmp := dest + ".partial"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	out := &restore.FilesystemOutput{TargetPath: tmp, OverwriteFiles: true, OverwriteDirectories: true, SkipOwners: true}
	if err := out.Init(ctx); err != nil {
		return err
	}
	if _, err := restore.Entry(ctx, rep, out, root, restore.Options{RestoreDirEntryAtDepth: math.MaxInt32}); err != nil {
		return fmt.Errorf("downloading copy %s: %w", key, err)
	}
	if err := os.RemoveAll(dest); err != nil {
		return err
	}
	return os.Rename(tmp, dest)
}

// Maintain runs Kopia's maintenance when it is due and this host's to run: it frees what
// retention dropped and, with a lock, extends the object locks of what is kept.
func (s *Store) Maintain(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep, err := s.open(ctx, false)
	if errors.Is(err, errEmpty) {
		return nil
	}
	if err != nil {
		return err
	}
	defer rep.Close(ctx)
	dr := rep.(repo.DirectRepository)
	p, err := maintenance.GetParams(ctx, rep)
	if err != nil {
		return err
	}
	if p.Owner != rep.ClientOptions().UsernameAtHost() {
		sched, err := maintenance.GetSchedule(ctx, dr)
		if err != nil {
			return err
		}
		var last time.Time
		for _, runs := range sched.Runs {
			for _, r := range runs {
				if r.End.After(last) {
					last = r.End
				}
			}
		}
		if last.IsZero() || time.Since(last) < takeOverAfter {
			return nil
		}
		if err := s.params(ctx, rep, func(p *maintenance.Params, me string) { p.Owner = me }); err != nil {
			return err
		}
	}
	return repo.DirectWriteSession(ctx, dr, repo.WriteSessionOptions{Purpose: "warpdock maintenance"}, func(ctx context.Context, w repo.DirectRepositoryWriter) error {
		return snapshotmaintenance.Run(ctx, w, maintenance.ModeAuto, false, maintenance.SafetyFull)
	})
}
