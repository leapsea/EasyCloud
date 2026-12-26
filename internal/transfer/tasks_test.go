package transfer

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/easycloud/easycloud/internal/config"
	"github.com/easycloud/easycloud/internal/database"
	"github.com/easycloud/easycloud/internal/media/transcode"
	"github.com/easycloud/easycloud/internal/pathguard"
	"github.com/easycloud/easycloud/internal/settings"
	"github.com/easycloud/easycloud/internal/storage/app"
)

// steadyTranscoder reports progress until just after the second progress tick.
type steadyTranscoder struct{}

func (steadyTranscoder) Validate(context.Context, pathguard.Subject, string, transcode.Options) error {
	return nil
}

func (steadyTranscoder) Transcode(ctx context.Context, _ pathguard.Subject, p string, _ transcode.Options) (string, error) {
	for range 101 {
		app.ReportProgress(ctx, 1)
		time.Sleep(10 * time.Millisecond)
	}
	return p, nil
}

// Progress updates run beside the task: they must not race with its final
// state (go test -race), nor be reported after it.
func TestProgressEndsBeforeFinalState(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := database.Open(ctx, config.Database{Driver: "sqlite"}, t.TempDir(), log)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.mkv"), make([]byte, 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files := app.NewFileService(pathguard.NewAdminAuthorizer(root), root, nil, nil, app.SystemClock{}, settings.Resolver{}, log)
	admin := pathguard.Subject{UserID: "u", IsAdmin: true}

	var mu sync.Mutex
	var seen []string
	finished := make(chan struct{})
	m := NewTaskManager(db, files, func(context.Context, string) (pathguard.Subject, bool) { return admin, true }, nil,
		func(_ string, t Task) {
			mu.Lock()
			defer mu.Unlock()
			seen = append(seen, t.Status)
			if t.Status == "done" || t.Status == "failed" {
				close(finished)
			}
		}, log)
	m.SetTranscoder(steadyTranscoder{})
	stopped := make(chan struct{})
	go func() { defer close(stopped); m.Run(ctx) }()
	defer func() { cancel(); <-stopped }()

	// Give Run time to mark leftovers of an earlier process as interrupted.
	time.Sleep(100 * time.Millisecond)
	if _, err := m.Create(ctx, admin, TaskTranscode, TaskParams{Sources: []string{"/a.mkv"}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	case <-time.After(20 * time.Second):
		t.Fatal("task did not finish")
	}
	time.Sleep(50 * time.Millisecond) // a late update would arrive now
	mu.Lock()
	defer mu.Unlock()
	if last := seen[len(seen)-1]; last != "done" || len(seen) < 4 { // queued, running, progress, done
		t.Fatalf("states %v", seen)
	}
}
