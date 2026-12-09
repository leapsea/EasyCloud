package app

import (
	"archive/tar"
	"archive/zip"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"github.com/bodgit/sevenzip"
	"github.com/nwaples/rardecode/v2"
	"github.com/ulikunitz/xz"

	"github.com/easycloud/easycloud/internal/pathguard"
	"github.com/easycloud/easycloud/internal/platform/errs"
)

const (
	maxExtractEntries = 200_000
	maxExtractBytes   = 1 << 40 // 1 TB: guards against zip bombs beyond the quota check
)

// archiveExts maps name suffixes to archive kinds; longer suffixes first.
var archiveExts = []struct{ ext, kind string }{
	{".tar.gz", "tgz"}, {".tgz", "tgz"},
	{".tar.xz", "txz"}, {".txz", "txz"},
	{".tar.bz2", "tbz"}, {".tbz2", "tbz"}, {".tbz", "tbz"},
	{".tar", "tar"}, {".zip", "zip"}, {".rar", "rar"}, {".7z", "7z"},
}

// ArchiveKind returns "zip", "tar", "tgz", "txz", "tbz", "rar", "7z" or "" for
// unsupported names.
func ArchiveKind(name string) string {
	n := strings.ToLower(name)
	for _, a := range archiveExts {
		if strings.HasSuffix(n, a.ext) {
			return a.kind
		}
	}
	return ""
}

func archiveBase(name string) string {
	n := strings.ToLower(name)
	for _, a := range archiveExts {
		if strings.HasSuffix(n, a.ext) {
			return name[:len(name)-len(a.ext)]
		}
	}
	return name
}

type entry struct {
	name  string
	dir   bool
	mode  os.FileMode
	size  int64 // -1: unknown (some rar entries)
	mod   time.Time
	open  func() (io.ReadCloser, error)
	isReg bool
}

// extractTarget places archive entries below root. With remap set (extracting
// into an existing folder), each top-level name of the archive is mapped once
// to a free name there ("a (1).txt"), so nothing that already exists is
// overwritten or merged into.
type extractTarget struct {
	r     *os.Root
	root  string
	remap bool
	tops  map[string]string
}

func (x *extractTarget) path(rel pathguard.RelPath, isDir bool) string {
	if !x.remap {
		return path.Join(x.root, rel.String())
	}
	segs := rel.Segments()
	top, ok := x.tops[segs[0]]
	if !ok {
		top = x.free(segs[0], isDir || len(segs) > 1)
		x.tops[segs[0]] = top
	}
	segs[0] = top
	return path.Join(append([]string{x.root}, segs...)...)
}

func (x *extractTarget) free(name string, dir bool) string {
	if _, err := x.r.Lstat(path.Join(x.root, name)); errors.Is(err, fs.ErrNotExist) {
		return name
	}
	base, ext := name, ""
	if !dir {
		ext = path.Ext(name)
		base = strings.TrimSuffix(name, ext)
	}
	for i := 1; i < 10000; i++ {
		cand := fmt.Sprintf("%s (%d)%s", base, i, ext)
		if _, err := x.r.Lstat(path.Join(x.root, cand)); errors.Is(err, fs.ErrNotExist) {
			return cand
		}
	}
	return name // writes then fail with a conflict
}

// Extract unpacks an archive and returns the display path it was unpacked to.
// With destDir empty it goes into a new folder next to the archive (named after
// it, renamed on conflict); otherwise straight into destDir, with clashing
// top-level names renamed. Every entry name is validated with pathguard.Parse
// and written through the grant root, so "../" entries, absolute paths and
// symlinks can never escape (Zip Slip).
func (s *FileService) Extract(ctx context.Context, sub pathguard.Subject, raw, destDir string) (string, error) {
	src, sh, err := s.check(ctx, sub, raw, pathguard.PermRead)
	if err != nil {
		return "", err
	}
	defer sh.Close()
	kind := ArchiveKind(src.Name())
	if kind == "" {
		return "", errs.ErrInvalidInput.WithDetail("unsupported archive type (zip, rar, 7z, tar, tar.gz, tar.xz, tar.bz2)")
	}
	f, err := sh.Root.Open(sh.Rel)
	if err != nil {
		return "", mapFSErr(err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return "", errs.ErrNotFound
	}

	var dest pathguard.RelPath
	var x *extractTarget
	created := false // dest was made by this call (removed again if over quota)
	if destDir == "" {
		dest, err = src.Parent().Join(archiveBase(src.Name()))
		if err != nil {
			return "", errs.ErrInvalidPath
		}
		dh, err := s.guard.Check(ctx, sub, dest, pathguard.PermWrite)
		if err != nil {
			return "", errs.ErrNotFound
		}
		defer dh.Close()
		var dh2 pathguard.Handle
		dest, dh2, _, err = s.resolveTarget(dh, dest, ConflictRename, true)
		if err != nil {
			return "", err
		}
		if err := dh2.Root.Mkdir(dh2.Rel, 0o755); err != nil {
			return "", mapFSErr(err)
		}
		created = true
		x = &extractTarget{r: dh2.Root, root: dh2.Rel}
	} else {
		dest, err = pathguard.Parse(destDir)
		if err != nil {
			return "", errs.ErrInvalidPath
		}
		dh, err := s.guard.Check(ctx, sub, dest, pathguard.PermWrite)
		if err != nil {
			return "", errs.ErrNotFound
		}
		defer dh.Close()
		if di, err := dh.Root.Stat(dh.Rel); err != nil || !di.IsDir() {
			return "", errs.ErrNotFound
		}
		x = &extractTarget{r: dh.Root, root: dh.Rel, remap: true, tops: map[string]string{}}
	}

	var entries []entry
	var total int64
	switch kind {
	case "zip":
		zr, err := zip.NewReader(f, fi.Size())
		if err != nil {
			return s.abortExtract(x, created, dest, errs.ErrInvalidInput.WithDetail("not a valid zip archive"))
		}
		for _, zf := range zr.File {
			zf := zf
			entries = append(entries, entry{name: zf.Name, dir: zf.FileInfo().IsDir(), mode: zf.Mode(), size: int64(zf.UncompressedSize64), mod: zf.Modified,
				isReg: zf.Mode().IsRegular(), open: func() (io.ReadCloser, error) { return zf.Open() }})
			total += int64(zf.UncompressedSize64)
		}
	case "7z":
		zr, err := sevenzip.NewReader(f, fi.Size())
		if err != nil {
			return s.abortExtract(x, created, dest, errs.ErrInvalidInput.WithDetail("not a valid 7z archive (encrypted archives are not supported)"))
		}
		for _, zf := range zr.File {
			zf := zf
			info := zf.FileInfo()
			entries = append(entries, entry{name: zf.Name, dir: info.IsDir(), mode: info.Mode(), size: int64(zf.UncompressedSize), mod: zf.Modified,
				isReg: info.Mode().IsRegular(), open: func() (io.ReadCloser, error) { return zf.Open() }})
			total += int64(zf.UncompressedSize)
		}
	default:
		// Tar and rar are streamed: entries are written as they are read.
		next, closeFn, err := streamEntries(kind, f)
		if err != nil {
			return s.abortExtract(x, created, dest, err)
		}
		defer closeFn()
		for n := 1; ; n++ {
			e, err := next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return dest.Display(), err
			}
			if n > maxExtractEntries {
				return dest.Display(), errs.ErrInvalidInput.WithDetail("too many entries")
			}
			if e.size > 0 {
				total += e.size
			}
			if total > maxExtractBytes {
				return dest.Display(), errs.ErrInvalidInput.WithDetail("archive too large")
			}
			if err := s.quotaForEntry(ctx, sub, dest, e.size); err != nil {
				return dest.Display(), err
			}
			if err := writeEntry(ctx, x, e); err != nil {
				return dest.Display(), err
			}
		}
		s.publish("created", dest, dest.Parent())
		return dest.Display(), nil
	}

	if len(entries) > maxExtractEntries || total > maxExtractBytes {
		return s.abortExtract(x, created, dest, errs.ErrInvalidInput.WithDetail("archive too large"))
	}
	if err := s.checkQuota(ctx, sub, dest, total); err != nil {
		return s.abortExtract(x, created, dest, err)
	}
	if p := progressFrom(ctx); p != nil {
		p(0)
	}
	for _, e := range entries {
		if err := writeEntry(ctx, x, e); err != nil {
			return dest.Display(), err
		}
	}
	s.publish("created", dest, dest.Parent())
	return dest.Display(), nil
}

// abortExtract fails before anything was written, removing the folder this
// call created for the archive.
func (s *FileService) abortExtract(x *extractTarget, created bool, dest pathguard.RelPath, err error) (string, error) {
	if created {
		_ = x.r.RemoveAll(x.root)
		return "", err
	}
	return dest.Display(), err
}

// streamEntries opens a sequential archive (tar variants, rar). next returns
// io.EOF after the last entry; each entry's reader is valid until next is
// called again.
func streamEntries(kind string, f io.Reader) (next func() (entry, error), closeFn func(), err error) {
	closeFn = func() {}
	if kind == "rar" {
		rr, err := rardecode.NewReader(f)
		if err != nil {
			return nil, closeFn, errs.ErrInvalidInput.WithDetail("not a valid rar archive")
		}
		return func() (entry, error) {
			h, err := rr.Next()
			if errors.Is(err, io.EOF) {
				return entry{}, io.EOF
			}
			if err != nil {
				return entry{}, errs.ErrInvalidInput.WithDetail("corrupt or multi-volume rar archive")
			}
			if h.Encrypted {
				return entry{}, errs.ErrInvalidInput.WithDetail("encrypted archives are not supported")
			}
			size := h.UnPackedSize
			if h.UnKnownSize {
				size = -1
			}
			return entry{name: h.Name, dir: h.IsDir, mode: h.Mode().Perm(), size: size, mod: h.ModificationTime,
				isReg: !h.IsDir && h.LinkType == 0 && h.Mode().Type() == 0, open: func() (io.ReadCloser, error) { return io.NopCloser(rr), nil }}, nil
		}, closeFn, nil
	}
	var r io.Reader = f
	switch kind {
	case "tgz":
		gz, err := gzip.NewReader(f)
		if err != nil {
			return nil, closeFn, errs.ErrInvalidInput.WithDetail("not a valid gzip stream")
		}
		closeFn = func() { gz.Close() }
		r = gz
	case "txz":
		xr, err := xz.NewReader(f)
		if err != nil {
			return nil, closeFn, errs.ErrInvalidInput.WithDetail("not a valid xz stream")
		}
		r = xr
	case "tbz":
		r = bzip2.NewReader(f)
	}
	tr := tar.NewReader(r)
	return func() (entry, error) {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return entry{}, io.EOF
		}
		if err != nil {
			return entry{}, errs.ErrInvalidInput.WithDetail("corrupt tar archive")
		}
		return entry{name: hdr.Name, dir: hdr.Typeflag == tar.TypeDir, mode: os.FileMode(hdr.Mode).Perm(), size: hdr.Size, mod: hdr.ModTime,
			isReg: hdr.Typeflag == tar.TypeReg, open: func() (io.ReadCloser, error) { return io.NopCloser(tr), nil }}, nil
	}, closeFn, nil
}

func (s *FileService) quotaForEntry(ctx context.Context, sub pathguard.Subject, dest pathguard.RelPath, n int64) error {
	if n <= 0 {
		return nil
	}
	return s.checkQuota(ctx, sub, dest, n)
}

// writeEntry validates one archive entry and writes it below root.
func writeEntry(ctx context.Context, x *extractTarget, e entry) error {
	r := x.r
	name := strings.TrimSuffix(strings.ReplaceAll(e.name, "\\", "/"), "/")
	if name == "" || name == "." {
		return nil
	}
	rel, err := pathguard.Parse(name)
	if err != nil || rel.IsRoot() || strings.HasPrefix(e.name, "/") {
		return errs.ErrInvalidInput.WithDetail(fmt.Sprintf("unsafe entry %q in archive", e.name))
	}
	target := x.path(rel, e.dir)
	if e.dir {
		return mapFSErr(r.MkdirAll(target, 0o755))
	}
	if !e.isReg {
		return nil // symlinks, devices and fifos are skipped
	}
	if err := r.MkdirAll(path.Dir(target), 0o755); err != nil {
		return mapFSErr(err)
	}
	in, err := e.open()
	if err != nil {
		return errs.ErrInvalidInput.WithDetail("cannot read archive entry")
	}
	defer in.Close()
	mode := os.FileMode(0o644)
	if e.mode&0o111 != 0 {
		mode = 0o755
	}
	out, err := r.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return mapFSErr(err)
	}
	// Cap each entry at its declared size (+1 to detect lying headers).
	limit := e.size + 1
	if e.size < 0 {
		limit = maxExtractBytes
	}
	n, err := io.Copy(&progressWriter{w: out, ctx: ctx, report: progressFrom(ctx)}, io.LimitReader(in, limit))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && e.size >= 0 && n > e.size {
		err = errs.ErrInvalidInput.WithDetail("archive entry larger than declared")
	}
	if err != nil {
		_ = r.Remove(target)
	}
	return err
}

// maxListEntries caps an archive listing; the rest is reported as truncated.
const maxListEntries = 10_000

// ArchiveItem is one entry of an archive listing.
type ArchiveItem struct {
	Name    string    `json:"name"` // slash-separated path inside the archive
	IsDir   bool      `json:"isDir"`
	Size    int64     `json:"size"` // -1 when unknown
	ModTime time.Time `json:"modTime"`
}

type ArchiveListing struct {
	Entries   []ArchiveItem `json:"entries"`
	Truncated bool          `json:"truncated"`
}

// ListArchive reads an archive's table of contents without extracting it.
// Symlinks and other special entries are left out; names are only cleaned
// for display (nothing is written, so they need no further validation).
func (s *FileService) ListArchive(ctx context.Context, sub pathguard.Subject, raw string) (ArchiveListing, error) {
	out := ArchiveListing{Entries: []ArchiveItem{}}
	src, sh, err := s.check(ctx, sub, raw, pathguard.PermRead)
	if err != nil {
		return out, err
	}
	defer sh.Close()
	kind := ArchiveKind(src.Name())
	if kind == "" {
		return out, errs.ErrInvalidInput.WithDetail("unsupported archive type")
	}
	f, err := sh.Root.Open(sh.Rel)
	if err != nil {
		return out, mapFSErr(err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return out, errs.ErrNotFound
	}
	add := func(e entry) bool {
		name := strings.Trim(strings.TrimPrefix(strings.ReplaceAll(e.name, "\\", "/"), "./"), "/")
		if name == "" || (!e.dir && !e.isReg) {
			return true
		}
		if len(out.Entries) >= maxListEntries {
			out.Truncated = true
			return false
		}
		out.Entries = append(out.Entries, ArchiveItem{Name: name, IsDir: e.dir, Size: e.size, ModTime: e.mod})
		return true
	}
	switch kind {
	case "zip":
		zr, err := zip.NewReader(f, fi.Size())
		if err != nil {
			return out, errs.ErrInvalidInput.WithDetail("not a valid zip archive")
		}
		for _, zf := range zr.File {
			if !add(entry{name: zf.Name, dir: zf.FileInfo().IsDir(), isReg: zf.Mode().IsRegular(), size: int64(zf.UncompressedSize64), mod: zf.Modified}) {
				break
			}
		}
	case "7z":
		zr, err := sevenzip.NewReader(f, fi.Size())
		if err != nil {
			return out, errs.ErrInvalidInput.WithDetail("not a valid 7z archive (encrypted archives are not supported)")
		}
		for _, zf := range zr.File {
			info := zf.FileInfo()
			if !add(entry{name: zf.Name, dir: info.IsDir(), isReg: info.Mode().IsRegular(), size: int64(zf.UncompressedSize), mod: zf.Modified}) {
				break
			}
		}
	default:
		// Sequential formats are read through (each entry's data is skipped).
		next, closeFn, err := streamEntries(kind, f)
		if err != nil {
			return out, err
		}
		defer closeFn()
		for {
			if err := ctx.Err(); err != nil {
				return out, err
			}
			e, err := next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				if len(out.Entries) == 0 {
					return out, err
				}
				out.Truncated = true // show what could be read of a damaged archive
				break
			}
			if !add(e) {
				break
			}
		}
	}
	return out, nil
}
