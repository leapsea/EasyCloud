package app

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/easycloud/easycloud/internal/pathguard"
	"github.com/easycloud/easycloud/internal/platform/errs"
)

// Already-compressed formats are stored as-is: deflating them only costs CPU.
var storedExt = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".heic": true, ".avif": true,
	".mp4": true, ".mkv": true, ".mov": true, ".avi": true, ".webm": true, ".mp3": true, ".aac": true, ".flac": true, ".m4a": true, ".ogg": true,
	".zip": true, ".gz": true, ".xz": true, ".7z": true, ".rar": true, ".zst": true, ".bz2": true,
	".docx": true, ".xlsx": true, ".pptx": true, ".pdf": true,
}

// archiveFile is one walked item: its name inside the archive and, for
// regular files, a way to read it. Directories have open == nil.
type archiveFile struct {
	name string
	info fs.FileInfo
	open func() (io.ReadCloser, error)
}

// walkSources visits the given paths (files or directories) in archive order.
// Every read goes through the caller's grant roots; symlinks are skipped, as
// are reserved folders (trash of a mounted folder) and unreadable entries.
func (s *FileService) walkSources(ctx context.Context, sub pathguard.Subject, paths []string, fn func(archiveFile) error) error {
	type item struct {
		p pathguard.RelPath
		h pathguard.Handle
	}
	var items []item
	defer func() {
		for _, it := range items {
			it.h.Close()
		}
	}()
	for _, raw := range paths {
		p, h, err := s.check(ctx, sub, raw, pathguard.PermRead)
		if err != nil {
			return err
		}
		items = append(items, item{p, h})
	}
	used := map[string]bool{}
	for _, it := range items {
		base := it.p.Name()
		if base == "" {
			base = "files"
		}
		for i := 2; used[base]; i++ { // two selected items with the same name
			base = strings.TrimSuffix(it.p.Name(), path.Ext(it.p.Name())) + " (" + itoa(i) + ")" + path.Ext(it.p.Name())
		}
		used[base] = true
		root := it.h.Root
		err := fs.WalkDir(root.FS(), it.h.Rel, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // unreadable entries are skipped, not fatal
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if d.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			name := base
			switch {
			case p == it.h.Rel:
			case it.h.Rel == ".":
				name = base + "/" + p
			default:
				name = base + "/" + strings.TrimPrefix(p, it.h.Rel+"/")
			}
			if d.IsDir() && pathguard.IsReservedName(d.Name()) {
				return fs.SkipDir // trash of a mounted folder, at any depth
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			if d.IsDir() {
				return fn(archiveFile{name: name, info: info})
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			return fn(archiveFile{name: name, info: info, open: func() (io.ReadCloser, error) { return root.Open(p) }})
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// WriteZip streams the given paths (files or directories) as one zip archive.
func (s *FileService) WriteZip(ctx context.Context, sub pathguard.Subject, paths []string, w io.Writer) error {
	zw := zip.NewWriter(w)
	err := s.walkSources(ctx, sub, paths, func(a archiveFile) error {
		if a.open == nil {
			_, err := zw.CreateHeader(&zip.FileHeader{Name: a.name + "/", Modified: a.info.ModTime(), Method: zip.Store})
			return err
		}
		hdr, err := zip.FileInfoHeader(a.info)
		if err != nil {
			return err
		}
		hdr.Name = a.name
		hdr.Method = zip.Deflate
		if storedExt[strings.ToLower(path.Ext(a.name))] {
			hdr.Method = zip.Store
		}
		dst, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		return copySource(ctx, dst, a)
	})
	if err != nil {
		return err
	}
	return zw.Close()
}

// writeTarGz streams the given paths as one gzip-compressed tar archive.
func (s *FileService) writeTarGz(ctx context.Context, sub pathguard.Subject, paths []string, w io.Writer) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	err := s.walkSources(ctx, sub, paths, func(a archiveFile) error {
		hdr, err := tar.FileInfoHeader(a.info, "")
		if err != nil {
			return err
		}
		hdr.Name = a.name
		hdr.Uname, hdr.Gname, hdr.Uid, hdr.Gid = "", "", 0, 0
		if a.open == nil {
			hdr.Name += "/"
			return tw.WriteHeader(hdr)
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		return copySource(ctx, tw, a)
	})
	if err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

// copySource copies one file into an archive, reporting progress. A file that
// vanished since the walk is skipped.
func copySource(ctx context.Context, dst io.Writer, a archiveFile) error {
	f, err := a.open()
	if err != nil {
		return nil
	}
	defer f.Close()
	_, err = io.Copy(&progressWriter{w: dst, ctx: ctx, report: progressFrom(ctx)}, f)
	return err
}

// CompressKind returns "zip" or "tgz" for the archive names Compress can
// write, or "" otherwise. RAR and 7z can be extracted but not created.
func CompressKind(name string) string {
	switch k := ArchiveKind(name); k {
	case "zip", "tgz":
		return k
	}
	return ""
}

// Compress packs the given paths into a new archive at dest (renamed on
// conflict) and returns its display path. The format follows dest's extension
// (.zip, .tar.gz or .tgz). A partly written archive is removed on failure.
func (s *FileService) Compress(ctx context.Context, sub pathguard.Subject, sources []string, destRaw string) (string, error) {
	dest, err := pathguard.Parse(destRaw)
	if err != nil || dest.IsRoot() {
		return "", errs.ErrInvalidPath
	}
	kind := CompressKind(dest.Name())
	if kind == "" {
		return "", errs.ErrInvalidInput.WithDetail("archive name must end in .zip, .tar.gz or .tgz")
	}
	var total int64
	for _, raw := range sources {
		src, sh, err := s.check(ctx, sub, raw, pathguard.PermRead)
		if err != nil {
			return "", err
		}
		fi, err := sh.Root.Stat(sh.Rel)
		sh.Close()
		if err != nil {
			return "", mapFSErr(err)
		}
		if dest.HasPrefix(src) {
			return "", errs.ErrInvalidInput.WithDetail("cannot put an archive inside a folder being compressed")
		}
		if fi.IsDir() && s.quota != nil {
			total += s.quota.TreeSize(ctx, src)
		} else {
			total += fi.Size()
		}
	}
	th, err := s.guard.Check(ctx, sub, dest, pathguard.PermWrite)
	if err != nil {
		return "", errs.ErrNotFound
	}
	defer th.Close()
	dest, th, _, err = s.resolveTarget(th, dest, ConflictRename, false)
	if err != nil {
		return "", err
	}
	// The archive is at most about as large as its sources.
	if err := s.checkQuota(ctx, sub, dest, total); err != nil {
		return "", err
	}
	out, err := th.Root.OpenFile(th.Rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", mapFSErr(err)
	}
	bw := bufio.NewWriterSize(out, 1<<20)
	if kind == "zip" {
		err = s.WriteZip(ctx, sub, sources, bw)
	} else {
		err = s.writeTarGz(ctx, sub, sources, bw)
	}
	if err == nil {
		err = bw.Flush()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = th.Root.Remove(th.Rel)
		return "", err
	}
	s.publish("created", dest.Parent())
	return dest.Display(), nil
}

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return itoa(i/10) + string(rune('0'+i%10))
}
