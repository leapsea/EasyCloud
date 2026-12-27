// Package anonymous implements the public drive: one directory below the data
// root that anybody may browse, download from and upload to without signing in.
//
// It is kept apart from the application's authentication and authorization:
// it has its own endpoints (/api/anonymous/*) and its own Authorizer, which
// knows that single directory and nothing else. The visitor is not a user, has
// no session and no grants, so the identity means nothing to any other endpoint.
package anonymous

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/easycloud/easycloud/internal/identity"
	"github.com/easycloud/easycloud/internal/pathguard"
	"github.com/easycloud/easycloud/internal/platform/errs"
	"github.com/easycloud/easycloud/internal/settings"
)

const (
	// DefaultPath is the public directory until an administrator picks another.
	DefaultPath = "/anonymous"
	pathKey     = "anonymous.path"

	// visitorID cannot collide with a user ID (those are random hex/base64url).
	visitorID = "@anonymous"

	// maxFiles bounds the directory: empty files cost no quota, but each one
	// costs an inode and time in every usage count.
	maxFiles = 20000

	reapEvery = time.Hour
)

// Visitor is the subject of every anonymous request.
var Visitor = pathguard.Subject{UserID: visitorID, Username: "visitor"}

var (
	ErrOff         = errs.New(404, "ANONYMOUS_OFF")
	ErrFull        = errs.New(507, "ANONYMOUS_FULL")
	ErrDirInUse    = errs.New(409, "ANONYMOUS_DIR_IN_USE")
	ErrBadLocation = errs.New(400, "ANONYMOUS_BAD_LOCATION")
	errNotFolder   = errs.New(409, "ANONYMOUS_NOT_A_FOLDER")
)

// Config is what an administrator can change.
type Config struct {
	Enabled       bool   `json:"enabled"`
	Path          string `json:"path"`          // display path of the public directory
	TotalSize     int64  `json:"totalSize"`     // bytes, > 0
	MaxFileSize   int64  `json:"maxFileSize"`   // bytes, 0 = only bounded by TotalSize
	RetentionDays int64  `json:"retentionDays"` // 0 = keep forever
}

type Service struct {
	root *os.Root
	set  settings.Resolver
	log  *slog.Logger
}

func New(root *os.Root, set settings.Resolver, log *slog.Logger) *Service {
	return &Service{root: root, set: set, log: log}
}

// Guard authorizes the public directory only, and only while the drive is on.
func (s *Service) Guard() pathguard.Authorizer {
	return pathguard.NewGrantAuthorizer(s.root, grants{s})
}

type grants struct{ s *Service }

func (g grants) GrantsFor(ctx context.Context, userID string) ([]pathguard.Grant, error) {
	if userID != visitorID {
		return nil, nil
	}
	c, err := g.s.Config(ctx)
	if err != nil || !c.Enabled {
		return nil, err
	}
	base, err := g.s.base(ctx)
	if err != nil {
		return nil, err
	}
	return []pathguard.Grant{{Path: base, Perm: pathguard.PermRW}}, nil
}

func (s *Service) Config(ctx context.Context) (Config, error) {
	var c Config
	on, _, err := s.set.Int(ctx, settings.AnonymousEnabled)
	if err != nil {
		return c, err
	}
	c.Enabled = on == 1
	base, err := s.base(ctx)
	if err != nil {
		return c, err
	}
	c.Path = base.Display()
	if c.TotalSize, _, err = s.set.Int(ctx, settings.AnonymousTotalSize); err != nil {
		return c, err
	}
	if c.MaxFileSize, _, err = s.set.Int(ctx, settings.AnonymousMaxFileSize); err != nil {
		return c, err
	}
	c.RetentionDays, _, err = s.set.Int(ctx, settings.AnonymousRetentionDays)
	return c, err
}

const (
	maxBytes = 1 << 50
	maxDays  = 3650
)

// Update validates and stores the configuration. Enabled is written last, so
// the drive never opens with limits that failed to save.
func (s *Service) Update(ctx context.Context, by string, c Config) error {
	if c.TotalSize <= 0 || c.TotalSize > maxBytes || c.MaxFileSize < 0 || c.MaxFileSize > maxBytes ||
		c.RetentionDays < 0 || c.RetentionDays > maxDays {
		return errs.ErrInvalidInput
	}
	base, err := location(c.Path)
	if err != nil {
		return err
	}
	cur, err := s.base(ctx)
	if err != nil {
		return err
	}
	// A newly chosen location is checked right away, not only when switched on.
	if c.Enabled || !base.Equal(cur) {
		if err := s.claim(ctx, by, base, c.Enabled); err != nil {
			return err
		}
	}
	if err := s.set.Store.Set(ctx, pathKey, base.Display(), by); err != nil {
		return err
	}
	on := int64(0)
	if c.Enabled {
		on = 1
	}
	for _, kv := range []struct {
		k settings.Key[int64]
		v int64
	}{
		{settings.AnonymousTotalSize, c.TotalSize},
		{settings.AnonymousMaxFileSize, c.MaxFileSize},
		{settings.AnonymousRetentionDays, c.RetentionDays},
		{settings.AnonymousEnabled, on},
	} {
		if err := s.set.Store.Set(ctx, kv.k.Name, strconv.FormatInt(kv.v, 10), by); err != nil {
			return err
		}
	}
	return nil
}

// claimed holds the display path of the directory prepared for the drive.
const claimed = "anonymous.claimed"

// location validates a configured directory. The data root and /user would
// publish everybody's personal files.
func location(raw string) (pathguard.RelPath, error) {
	p, err := pathguard.Parse(raw)
	if err != nil {
		return p, errs.ErrInvalidPath
	}
	if p.IsRoot() || p.Segments()[0] == identity.HomeRoot {
		return p, ErrBadLocation.WithDetail(map[string]string{"path": p.Display()})
	}
	return p, nil
}

// claim prepares the directory. A missing one is created only when the drive is
// being switched on; while it is off, nothing appears on disk. A folder that already
// holds files belongs to somebody: publishing it, and later expiring its
// files, must not happen by accident. Only the current location counts as
// ours, since a former one is private again and may have been put to other use.
func (s *Service) claim(ctx context.Context, by string, base pathguard.RelPath, create bool) error {
	owner, _, err := s.set.Store.Get(ctx, claimed)
	if err != nil {
		return err
	}
	ours := owner == base.Display()
	// Every level must be a real directory: a symlink could lead into a place
	// that location() refuses.
	p := ""
	for _, seg := range base.Segments() {
		p = path.Join(p, seg)
		fi, err := s.root.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			if !create {
				return nil // claimed when the drive is switched on
			}
			break
		}
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return errNotFolder
		}
	}
	if err := s.root.MkdirAll(base.String(), 0o755); err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return errs.New(403, "FS_PERMISSION_DENIED").Wrap(err)
		}
		return err
	}
	if ours {
		return nil
	}
	des, err := fs.ReadDir(s.root.FS(), base.String())
	if err != nil {
		return err
	}
	for _, de := range des {
		// A separately mounted folder may hold its own reserved directory.
		if !pathguard.IsReservedName(de.Name()) {
			return ErrDirInUse.WithDetail(map[string]string{"path": base.Display()})
		}
	}
	return s.set.Store.Set(ctx, claimed, base.Display(), by)
}

// PathMoved keeps the drive on its directory when that is renamed or moved.
// A move into a place that must not be public is not followed: the drive then
// starts over with an empty directory at the configured location.
func (s *Service) PathMoved(ctx context.Context, from, to pathguard.RelPath) {
	base, err := s.base(ctx)
	if err != nil || !base.HasPrefix(from) {
		return
	}
	np := to
	for _, seg := range base.Segments()[len(from.Segments()):] {
		if np, err = np.Join(seg); err != nil {
			return
		}
	}
	if _, err := location(np.Display()); err != nil {
		s.log.Warn("anonymous drive: its folder was moved to a private location; not following", "to", np.Display())
		return
	}
	for _, k := range []string{claimed, pathKey} {
		if err := s.set.Store.Set(ctx, k, np.Display(), "system"); err != nil {
			s.log.Error("anonymous drive: following its moved folder", "err", err)
			return
		}
	}
}

// Ensure recreates the directory if it was deleted.
func (s *Service) Ensure(ctx context.Context) error {
	base, err := s.base(ctx)
	if err != nil {
		return err
	}
	return s.root.MkdirAll(base.String(), 0o755)
}

// base is the configured directory.
func (s *Service) base(ctx context.Context) (pathguard.RelPath, error) {
	raw, ok, err := s.set.Store.Get(ctx, pathKey)
	if err != nil {
		return pathguard.RelPath{}, err
	}
	if !ok {
		raw = DefaultPath
	}
	return location(raw)
}

// Path maps a path as visitors see it ("/" is the public directory) to a
// display path in the data root.
func (s *Service) Path(ctx context.Context, raw string) (string, error) {
	if raw == "" {
		raw = "/"
	}
	rel, err := pathguard.Parse(raw)
	if err != nil {
		return "", errs.ErrInvalidPath
	}
	p, err := s.base(ctx)
	if err != nil {
		return "", err
	}
	for _, seg := range rel.Segments() {
		if p, err = p.Join(seg); err != nil {
			return "", errs.ErrInvalidPath
		}
	}
	return p.Display(), nil
}

// Rel is the inverse of Path.
func (s *Service) Rel(ctx context.Context, display string) string {
	base, err := s.base(ctx)
	if err != nil {
		return "/"
	}
	r, ok := strings.CutPrefix(display, base.Display())
	if !ok || r == "" {
		return "/"
	}
	return r
}

// Owner implements transfer.PublicSpace.
func (s *Service) Owner() string { return visitorID }

// Usage counts the files on disk, whoever put them there. It reads the
// directory instead of the index, which lags behind bursts of uploads.
func (s *Service) Usage(ctx context.Context) (bytes int64, files int, err error) {
	err = s.walk(ctx, func(_ string, fi fs.FileInfo) {
		bytes += fi.Size()
		files++
	})
	return bytes, files, err
}

// walk visits every regular file. Entries that vanish meanwhile are skipped.
func (s *Service) walk(ctx context.Context, fn func(p string, fi fs.FileInfo)) error {
	base, err := s.base(ctx)
	if err != nil {
		return err
	}
	err = fs.WalkDir(s.root.FS(), base.String(), func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.IsDir() && pathguard.IsReservedName(d.Name()) {
			return fs.SkipDir
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			fn(p, fi)
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// Admit decides whether an upload of size bytes may start. reserved and
// pending are the declared bytes and the number of uploads still in progress.
func (s *Service) Admit(ctx context.Context, size, reserved int64, pending int) error {
	c, err := s.Config(ctx)
	if err != nil {
		return err
	}
	if !c.Enabled {
		return ErrOff
	}
	if c.MaxFileSize > 0 && size > c.MaxFileSize {
		return errs.ErrTooLarge.WithDetail(map[string]int64{"limit": c.MaxFileSize, "actual": size})
	}
	used, files, err := s.Usage(ctx)
	if err != nil {
		return err
	}
	// Written as a subtraction: size comes from the client and could overflow a sum.
	if size > c.TotalSize-used-reserved || files+pending >= maxFiles {
		return ErrFull.WithDetail(map[string]int64{"limit": c.TotalSize, "used": used + reserved, "actual": size})
	}
	return nil
}

// Run deletes expired files. It leaves a missing directory alone: that comes
// back when somebody opens the drive.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(reapEvery)
	defer t.Stop()
	for {
		if n, err := s.Reap(ctx, time.Now()); err != nil {
			s.log.Error("anonymous drive cleanup", "err", err)
		} else if n > 0 {
			s.log.Info("anonymous drive: expired files deleted", "files", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Reap permanently deletes files that have been in the drive for longer than
// the retention. The age counts from the later of mtime and ctime: moving an
// old file in changes its ctime, so it gets the full retention too. Nothing is
// deleted while the drive is off. Folders are kept; only signed-in users can
// create them.
func (s *Service) Reap(ctx context.Context, now time.Time) (int, error) {
	c, err := s.Config(ctx)
	if err != nil || !c.Enabled || c.RetentionDays == 0 {
		return 0, err
	}
	cut := now.Add(-time.Duration(c.RetentionDays) * 24 * time.Hour)
	var expired []string
	if err := s.walk(ctx, func(p string, fi fs.FileInfo) {
		if fi.ModTime().Before(cut) && changedAt(fi).Before(cut) {
			expired = append(expired, path.Clean(p))
		}
	}); err != nil {
		return 0, err
	}
	n := 0
	var failed error
	for _, p := range expired {
		if err := s.root.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed = errors.Join(failed, err)
			continue
		}
		n++
	}
	return n, failed
}
