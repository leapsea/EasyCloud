package app_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func read(t *testing.T, base, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(base, rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

// Compress then extract straight into an existing folder: clashing top-level
// names are renamed, nothing already there is touched.
func TestCompressAndExtractInto(t *testing.T) {
	svc, dir := setup(t)
	ctx := context.Background()
	write(t, dir, "src/docs/a.txt", "A")
	write(t, dir, "src/docs/sub/b.txt", "B")
	write(t, dir, "src/c.txt", "C")
	write(t, dir, "out/c.txt", "old")
	os.MkdirAll(filepath.Join(dir, "out/docs"), 0o755)

	for _, name := range []string{"pack.zip", "pack.tar.gz"} {
		got, err := svc.Compress(ctx, admin, []string{"/src/docs", "/src/c.txt"}, "/src/"+name)
		if err != nil || got != "/src/"+name {
			t.Fatalf("compress %s: %q %v", name, got, err)
		}
	}
	// A second archive with the same name is renamed, not overwritten.
	if got, err := svc.Compress(ctx, admin, []string{"/src/c.txt"}, "/src/pack.zip"); err != nil || got != "/src/pack (1).zip" {
		t.Fatalf("compress again: %q %v", got, err)
	}
	if _, err := svc.Compress(ctx, admin, []string{"/src/docs"}, "/src/docs/self.zip"); code(err) != "INVALID_INPUT" {
		t.Fatalf("archive inside source: %v", err)
	}

	got, err := svc.Extract(ctx, admin, "/src/pack.zip", "/out")
	if err != nil || got != "/out" {
		t.Fatalf("extract zip: %q %v", got, err)
	}
	if read(t, dir, "out/c.txt") != "old" || read(t, dir, "out/c (1).txt") != "C" ||
		read(t, dir, "out/docs (1)/sub/b.txt") != "B" || read(t, dir, "out/docs (1)/a.txt") != "A" {
		t.Fatal("zip extracted into the wrong places")
	}
	if _, err := svc.Extract(ctx, admin, "/src/pack.tar.gz", "/out"); err != nil {
		t.Fatal(err)
	}
	if read(t, dir, "out/c (2).txt") != "C" || read(t, dir, "out/docs (2)/sub/b.txt") != "B" {
		t.Fatal("tar.gz extracted into the wrong places")
	}
	// Without a destination: a new folder next to the archive.
	if got, err := svc.Extract(ctx, admin, "/src/pack.tar.gz", ""); err != nil || got != "/src/pack" || read(t, dir, "src/pack/docs/a.txt") != "A" {
		t.Fatalf("extract to sibling: %q %v", got, err)
	}
}

// 7z, tar.xz and tar.bz2 archives made by bsdtar (libarchive) extract too.
func TestExtractMoreFormats(t *testing.T) {
	bsdtar, err := exec.LookPath("bsdtar")
	if err != nil {
		t.Skip("bsdtar not installed")
	}
	svc, dir := setup(t)
	ctx := context.Background()
	write(t, dir, "in/top/x.txt", "X")
	for name, args := range map[string][]string{
		"a.7z":      {"--format", "7zip", "-cf"},
		"a.tar.xz":  {"-cJf"},
		"a.tar.bz2": {"-cjf"},
	} {
		cmd := exec.Command(bsdtar, append(args, filepath.Join(dir, name), "-C", filepath.Join(dir, "in"), "top")...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("bsdtar %s: %v %s", name, err, out)
		}
		got, err := svc.Extract(ctx, admin, "/"+name, "")
		if err != nil {
			t.Fatalf("extract %s: %v", name, err)
		}
		if read(t, dir, got[1:]+"/top/x.txt") != "X" {
			t.Fatalf("%s content", name)
		}
	}
}

func TestListArchive(t *testing.T) {
	svc, dir := setup(t)
	ctx := context.Background()
	write(t, dir, "src/docs/sub/b.txt", "BB")
	write(t, dir, "src/c.txt", "C")
	for _, name := range []string{"p.zip", "p.tar.gz"} {
		if _, err := svc.Compress(ctx, admin, []string{"/src/docs", "/src/c.txt"}, "/"+name); err != nil {
			t.Fatal(err)
		}
		l, err := svc.ListArchive(ctx, admin, "/"+name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := map[string]int64{}
		for _, e := range l.Entries {
			if e.IsDir {
				got[e.Name+"/"] = 0
			} else {
				got[e.Name] = e.Size
			}
		}
		if l.Truncated || got["docs/sub/b.txt"] != 2 || got["c.txt"] != 1 || len(got) != 4 {
			t.Fatalf("%s listing: %+v", name, l)
		}
	}
	if _, err := svc.ListArchive(ctx, admin, "/src/c.txt"); code(err) != "INVALID_INPUT" {
		t.Fatalf("non-archive: %v", err)
	}
}
