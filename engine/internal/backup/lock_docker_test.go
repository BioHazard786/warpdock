//go:build docker

package backup

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// The promise of the feature, against a real S3 server with Object Lock: someone holding the
// bucket key deletes all they can, and the copy still restores.
func TestCopiesSurviveTheBucketKey(t *testing.T) {
	ctx := context.Background()
	out, err := exec.Command("docker", "run", "-d", "--rm", "-p", "127.0.0.1::9000", "cgr.dev/chainguard/minio:latest", "server", "/tmp/data").CombinedOutput()
	if err != nil {
		t.Fatalf("starting MinIO: %v %s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	id := lines[len(lines)-1]
	t.Cleanup(func() { exec.Command("docker", "rm", "-f", "-v", id).Run() })
	port, err := exec.Command("docker", "port", id, "9000").CombinedOutput()
	if err != nil {
		t.Fatalf("docker port: %v %s", err, port)
	}
	endpoint := strings.TrimSpace(strings.Split(string(port), "\n")[0])

	cl, err := minio.New(endpoint, &minio.Options{Creds: credentials.NewStaticV4("minioadmin", "minioadmin", "")})
	if err != nil {
		t.Fatal(err)
	}
	for try := 0; ; try++ {
		if err = cl.MakeBucket(ctx, "copies", minio.MakeBucketOptions{ObjectLocking: true}); err == nil {
			break
		}
		if try == 30 {
			t.Fatalf("creating the bucket: %v", err)
		}
		time.Sleep(time.Second)
	}

	cfg, err := Parse([]byte("password: correct horse battery\nlock: 2d\ndestination:\n  s3: { endpoint: '" + endpoint + "', bucket: copies, access_key: minioadmin, secret_key: minioadmin, insecure: true }\n"))
	if err != nil {
		t.Fatal(err)
	}
	s := NewStore(cfg, t.TempDir(), "alpha")
	if err := s.Put(ctx, "app", "20261216T020000.000000", "backup", time.Now(), snapshotDir(t, "precious rows")); err != nil {
		t.Fatal(err)
	}
	if err := s.Maintain(ctx); err != nil {
		t.Fatal(err)
	}

	time.Sleep(2 * time.Second)
	before := time.Now()
	time.Sleep(2 * time.Second)

	refused := 0
	for o := range cl.ListObjects(ctx, "copies", minio.ListObjectsOptions{WithVersions: true, Recursive: true}) {
		if o.Err != nil {
			t.Fatal(o.Err)
		}
		if cl.RemoveObject(ctx, "copies", o.Key, minio.RemoveObjectOptions{VersionID: o.VersionID}) != nil {
			refused++
		}
	}
	if refused == 0 {
		t.Fatal("no object was locked")
	}
	for o := range cl.ListObjects(ctx, "copies", minio.ListObjectsOptions{Recursive: true}) {
		if err := cl.RemoveObject(ctx, "copies", o.Key, minio.RemoveObjectOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if copies, err := s.List(ctx, "app"); err == nil && len(copies) != 0 {
		t.Fatalf("the delete did not hide the copy, so this test proves nothing: %+v", copies)
	}

	earlier := s.AsOf(before)
	copies, err := earlier.List(ctx, "app")
	if err != nil || len(copies) != 1 {
		t.Fatalf("reading the bucket as it was: %+v, %v", copies, err)
	}
	dest := filepath.Join(t.TempDir(), "fetched")
	if err := earlier.Fetch(ctx, "app", copies[0].Key, dest); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dest, "data", "0.tar")); err != nil || string(got) != "precious rows" {
		t.Fatalf("restored %q, %v", got, err)
	}
}
