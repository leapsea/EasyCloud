package anonymous

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/easycloud/easycloud/internal/config"
	"github.com/easycloud/easycloud/internal/pathguard"
	"github.com/easycloud/easycloud/internal/platform/errs"
	"github.com/easycloud/easycloud/internal/settings"
)

type memStore map[string]string

func (m memStore) Get(_ context.Context, n string) (string, bool, error) {
	v, ok := m[n]
	return v, ok, nil
}
func (m memStore) Set(_ context.Context, n, raw, _ string) error { m[n] = raw; return nil }
func (m memStore) Reset(_ context.Context, n string) error       { delete(m, n); return nil }

func newService(t *testing.T) (*Service, string) {
	t.Helper()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return New(root, settings.Resolver{Store: memStore{}, Cfg: &config.Config{}}, slog.New(slog.NewTextHandler(io.Discard, nil))), dir
}

func code(err error) string {
	if ae, ok := errs.As(err); ok {
		return ae.Code
	}
	return ""
}

func put(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

var on = Config{Enabled: true, Path: DefaultPath, TotalSize: 100, MaxFileSize: 60, RetentionDays: 7}

// A folder that already holds files must not become public by switching the drive on.
func TestExistingFolderIsNotPublished(t *testing.T) {
	s, dir := newService(t)
	ctx := context.Background()
	mine := filepath.Join(dir, "anonymous", "mine.txt")
	put(t, mine, "x")
	if err := s.Update(ctx, "a", on); code(err) != "ANONYMOUS_DIR_IN_USE" {
		t.Fatalf("enable over a used folder: %v", err)
	}
	if c, _ := s.Config(ctx); c.Enabled {
		t.Fatal("enabled anyway")
	}
	os.Remove(mine)
	if err := s.Update(ctx, "a", on); err != nil {
		t.Fatal(err)
	}
	// Once it is ours, contents do not block switching off and on again.
	put(t, mine, "x")
	off := on
	off.Enabled = false
	if err := s.Update(ctx, "a", off); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, "a", on); err != nil {
		t.Fatal(err)
	}
}

func TestReap(t *testing.T) {
	s, dir := newService(t)
	ctx := context.Background()
	if err := s.Update(ctx, "a", on); err != nil {
		t.Fatal(err)
	}
	in, outside := filepath.Join(dir, "anonymous", "sub", "a.txt"), filepath.Join(dir, "other", "b.txt")
	put(t, in, "a")
	put(t, outside, "b")
	// An old file moved in just now: only its mtime is old.
	old := time.Now().Add(-90 * 24 * time.Hour)
	os.Chtimes(in, old, old)
	if n, err := s.Reap(ctx, time.Now()); n != 0 || err != nil {
		t.Fatalf("deleted a file that just arrived: %d %v", n, err)
	}
	later := time.Now().Add(8 * 24 * time.Hour)
	for _, c := range []Config{
		{Enabled: false, Path: DefaultPath, TotalSize: 100, RetentionDays: 7}, // off: nothing is deleted
		{Enabled: true, Path: DefaultPath, TotalSize: 100, RetentionDays: 0},  // keep forever
	} {
		if err := s.Update(ctx, "a", c); err != nil {
			t.Fatal(err)
		}
		if n, _ := s.Reap(ctx, later); n != 0 {
			t.Fatalf("%+v: deleted %d", c, n)
		}
	}
	s.Update(ctx, "a", on)
	if n, err := s.Reap(ctx, later); n != 1 || err != nil {
		t.Fatalf("expired: %d %v", n, err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("a file outside the drive was deleted")
	}
	if _, err := os.Stat(filepath.Dir(in)); err != nil {
		t.Fatal("folder was deleted")
	}
}

func TestAdmitAndGuard(t *testing.T) {
	s, dir := newService(t)
	ctx := context.Background()
	if c := code(s.Admit(ctx, 1, 0, 0)); c != "ANONYMOUS_OFF" {
		t.Fatalf("off: %s", c)
	}
	g := s.Guard()
	pub, _ := pathguard.Parse("/anonymous/x")
	if _, err := g.Check(ctx, Visitor, pub, pathguard.PermRead); err == nil {
		t.Fatal("readable while off")
	}
	s.Update(ctx, "a", on)
	put(t, filepath.Join(dir, "anonymous", "x"), string(make([]byte, 40)))
	for _, tc := range []struct {
		size, reserved int64
		pending        int
		want           string
	}{
		{60, 0, 0, ""}, {61, 0, 0, "UPLOAD_TOO_LARGE"}, {60, 1, 1, "ANONYMOUS_FULL"},
		{0, 0, maxFiles, "ANONYMOUS_FULL"},
	} {
		if c := code(s.Admit(ctx, tc.size, tc.reserved, tc.pending)); c != tc.want {
			t.Fatalf("%+v: got %q", tc, c)
		}
	}
	for _, p := range []string{"/", "/user", "/anonymous2/x"} {
		rp, _ := pathguard.Parse(p)
		if _, err := g.Check(ctx, Visitor, rp, pathguard.PermRead); err == nil {
			t.Fatalf("visitor may read %s", p)
		}
	}
	// The guard knows the visitor only.
	if _, err := g.Check(ctx, pathguard.Subject{UserID: "u1"}, pub, pathguard.PermRead); err == nil {
		t.Fatal("another subject passed the public guard")
	}
	if _, err := s.Path(ctx, "/../user/a"); err == nil {
		t.Fatal("escaped the public directory")
	}
}

func TestLocation(t *testing.T) {
	s, dir := newService(t)
	ctx := context.Background()
	at := func(p string) Config { c := on; c.Path = p; return c }
	os.MkdirAll(filepath.Join(dir, "user", "bob"), 0o755)
	os.Symlink("user", filepath.Join(dir, "link"))
	put(t, filepath.Join(dir, "docs", "a.txt"), "x")
	for p, want := range map[string]string{
		"/": "ANONYMOUS_BAD_LOCATION", "/user": "ANONYMOUS_BAD_LOCATION", "/user/bob/pub": "ANONYMOUS_BAD_LOCATION",
		"/.easycloud/x": "INVALID_PATH", "/a/../user": "INVALID_PATH",
		"/link/bob": "ANONYMOUS_NOT_A_FOLDER", "/docs": "ANONYMOUS_DIR_IN_USE",
	} {
		if err := s.Update(ctx, "a", at(p)); code(err) != want {
			t.Errorf("%s: %v, want %s", p, err, want)
		}
	}
	used := at("/docs")
	used.Enabled = false
	if err := s.Update(ctx, "a", used); code(err) != "ANONYMOUS_DIR_IN_USE" {
		t.Errorf("used folder accepted while off: %v", err)
	}
	if c, _ := s.Config(ctx); c.Enabled || c.Path != DefaultPath {
		t.Fatalf("a refused location was stored: %+v", c)
	}
	readable := func(p string) bool {
		rp, _ := pathguard.Parse(p)
		h, err := s.Guard().Check(ctx, Visitor, rp, pathguard.PermRead)
		if err == nil {
			h.Close()
		}
		return err == nil
	}

	// Changing the location leaves the old files where they are, private again.
	if err := s.Update(ctx, "a", on); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "anonymous", "old.txt")
	put(t, old, "x")
	if err := s.Update(ctx, "a", at("/pub/drop")); err != nil {
		t.Fatal(err)
	}
	if readable("/anonymous/old.txt") || !readable("/pub/drop") {
		t.Fatal("access did not follow the location")
	}
	if n, err := s.Reap(ctx, time.Now().Add(30*24*time.Hour)); n != 0 || err != nil {
		t.Fatalf("reaped the former location: %d %v", n, err)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, "a", on); code(err) != "ANONYMOUS_DIR_IN_USE" {
		t.Fatalf("back to a former location with files: %v", err)
	}

	// Renames are followed, except into personal space.
	mv := func(from, to string) {
		f, _ := pathguard.Parse(from)
		g, _ := pathguard.Parse(to)
		s.PathMoved(ctx, f, g)
	}
	mv("/pub", "/public")
	if c, _ := s.Config(ctx); c.Path != "/public/drop" {
		t.Fatalf("after rename: %s", c.Path)
	}
	mv("/public", "/user/bob/public")
	if c, _ := s.Config(ctx); c.Path != "/public/drop" {
		t.Fatalf("followed into personal space: %s", c.Path)
	}
}
