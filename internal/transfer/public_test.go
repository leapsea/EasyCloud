package transfer

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/easycloud/easycloud/internal/settings"
)

type fakeSpace struct{ reserved int64 }

func (*fakeSpace) Owner() string                                    { return "@pub" }
func (*fakeSpace) Path(_ context.Context, p string) (string, error) { return p, nil }
func (*fakeSpace) Rel(_ context.Context, p string) string           { return p }
func (f *fakeSpace) Admit(_ context.Context, _, reserved int64, _ int) error {
	f.reserved = reserved
	return nil
}

// Abandoned public uploads give their space back; users' uploads and active ones stay.
func TestSweepPublic(t *testing.T) {
	space := &fakeSpace{}
	s, err := NewPublicService("/x/", space, t.TempDir(), nil, settings.Resolver{}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	add := func(id, owner string, age time.Duration) {
		os.WriteFile(filepath.Join(s.dir, id), []byte("x"), 0o600)
		os.WriteFile(filepath.Join(s.dir, id+".info"), []byte(`{"ID":"`+id+`","Size":10,"MetaData":{"owner":"`+owner+`"}}`), 0o600)
		at := time.Now().Add(-age)
		os.Chtimes(filepath.Join(s.dir, id), at, at)
	}
	add("idle", "@pub", 2*time.Hour)
	add("active", "@pub", time.Minute)
	add("users", "u1", 2*time.Hour)
	if _, err := s.reserve(context.Background(), "@pub", 5); err != nil || space.reserved != 20 {
		t.Fatalf("reserved %d, %v", space.reserved, err)
	}
	if err := s.SweepPublic(time.Now()); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"idle": false, "active": true, "users": true} {
		if _, err := os.Stat(filepath.Join(s.dir, id+".info")); (err == nil) != want {
			t.Errorf("%s kept = %v", id, err == nil)
		}
	}
	// 10 for the active upload, 5 for the reservation made above.
	if _, err := s.reserve(context.Background(), "@pub", 1); err != nil || space.reserved != 15 {
		t.Fatalf("reserved after the sweep %d, %v", space.reserved, err)
	}
}
