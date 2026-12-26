package transfer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/easycloud/easycloud/internal/audit"
	"github.com/easycloud/easycloud/internal/settings"
	"github.com/easycloud/easycloud/internal/storage/app"
	tus "github.com/tus/tusd/v2/pkg/handler"
)

// PublicSpace is the directory that uploads without a login go to.
type PublicSpace interface {
	// Owner is the user ID that public uploads are recorded under.
	Owner() string
	// Path maps a folder as the visitor sees it to one in the data root; Rel is the inverse.
	Path(ctx context.Context, raw string) (string, error)
	Rel(ctx context.Context, display string) string
	// Admit refuses an upload that exceeds the limits, given what the uploads
	// in progress have already been promised.
	Admit(ctx context.Context, size, reserved int64, pending int) error
}

const (
	// An unfinished public upload holds its declared size against the total, so
	// it is dropped soon after data stops arriving.
	publicIdle       = time.Hour
	publicSweepEvery = 10 * time.Minute
	// How long a reservation counts before the upload shows up on disk.
	creationGrace = time.Minute
)

type publicUploads struct {
	space PublicSpace
	mu    sync.Mutex
	// fresh: reservations whose .info file tusd may not have written yet.
	fresh map[string]reservation
}

type reservation struct {
	size int64
	at   time.Time
}

// NewPublicService serves uploads into space at base. Its requests must carry
// a fixed subject; files authorizes that subject for the space only.
func NewPublicService(base string, space PublicSpace, dataRoot string, files *app.FileService, s settings.Resolver, rec *audit.Recorder, log *slog.Logger) (*Service, error) {
	return newService(base, &publicUploads{space: space, fresh: map[string]reservation{}}, dataRoot, files, s, rec, log)
}

// shown is the path reported to the client.
func (s *Service) shown(ctx context.Context, display string) string {
	if s.public != nil {
		return s.public.space.Rel(ctx, display)
	}
	return display
}

// reserve admits an upload and returns its ID. Admissions run one at a time:
// parallel requests would otherwise all see the same free space.
func (s *Service) reserve(ctx context.Context, owner string, size int64) (string, error) {
	p := s.public
	p.mu.Lock()
	defer p.mu.Unlock()
	open, err := s.openUploads(owner)
	if err != nil {
		return "", err
	}
	for id, r := range p.fresh {
		if time.Since(r.at) > creationGrace {
			delete(p.fresh, id)
		} else {
			open[id] = r
		}
	}
	var reserved int64
	for _, r := range open {
		reserved += r.size
	}
	if err := p.space.Admit(ctx, size, reserved, len(open)); err != nil {
		return "", err
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := hex.EncodeToString(b)
	p.fresh[id] = reservation{size: size, at: time.Now()}
	return id, nil
}

// release drops the reservation of a finished upload.
func (s *Service) release(id string) {
	if s.public == nil {
		return
	}
	s.public.mu.Lock()
	delete(s.public.fresh, id)
	s.public.mu.Unlock()
}

// openUploads lists the owner's unfinished uploads. at is the last write.
func (s *Service) openUploads(owner string) (map[string]reservation, error) {
	des, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	out := map[string]reservation{}
	for _, de := range des {
		id, ok := strings.CutSuffix(de.Name(), ".info")
		if !ok {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.dir, de.Name()))
		if err != nil {
			continue // finished meanwhile
		}
		var info tus.FileInfo
		if json.Unmarshal(b, &info) != nil || info.MetaData[metaOwner] != owner {
			continue
		}
		fi, err := os.Stat(filepath.Join(s.dir, id))
		if err != nil {
			continue // data already moved into place
		}
		out[id] = reservation{size: info.Size, at: fi.ModTime()}
	}
	return out, nil
}

// StartPublicJanitor frees the space held by abandoned public uploads.
func (s *Service) StartPublicJanitor(ctx context.Context) {
	t := time.NewTicker(publicSweepEvery)
	defer t.Stop()
	for {
		if err := s.SweepPublic(time.Now()); err != nil {
			s.log.Error("public upload janitor", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// SweepPublic removes public uploads that received nothing for publicIdle.
func (s *Service) SweepPublic(now time.Time) error {
	open, err := s.openUploads(s.public.space.Owner())
	if err != nil {
		return err
	}
	for id, r := range open {
		if now.Sub(r.at) < publicIdle {
			continue
		}
		_ = os.Remove(filepath.Join(s.dir, id))
		_ = os.Remove(filepath.Join(s.dir, id+".info"))
	}
	return nil
}
