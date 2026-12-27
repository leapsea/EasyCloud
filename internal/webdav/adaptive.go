package webdav

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/easycloud/easycloud/internal/media/hls"
	"github.com/easycloud/easycloud/internal/platform/httpx"
	"golang.org/x/net/webdav"
)

// streamDir 是账号地址下存放多码率播放列表与分片的隐藏路径，不会出现在目录列表里。
const streamDir = ".easycloud-hls"

// adaptiveFS 在 VFS 之上把每个视频替换成同名的虚拟 .m3u8：原视频既不列出也不可访问，
// 整个账号只读。每个请求新建一个实例，因此目录列表可以缓存到请求结束。
type adaptiveFS struct {
	inner *VFS
	dirs  map[string]map[string]item
	order map[string][]string
}

// item 是目录里显示出来的一项。video 非空时为虚拟播放列表，值是原视频在 VFS 中的路径。
type item struct {
	info  fs.FileInfo
	video string
}

func newAdaptiveFS(v *VFS) *adaptiveFS {
	return &adaptiveFS{inner: v, dirs: map[string]map[string]item{}, order: map[string][]string{}}
}

// sourceName 取文件在磁盘上的名字：别名可能不带扩展名，不能用来判断是不是视频。
func sourceName(fi fs.FileInfo) string {
	switch v := fi.(type) {
	case readOnlyInfo:
		return sourceName(v.FileInfo)
	case renamed:
		return sourceName(v.FileInfo)
	}
	return fi.Name()
}

// list 读取目录并决定每个视频的显示名。
func (a *adaptiveFS) list(ctx context.Context, dir string) (map[string]item, error) {
	if m, ok := a.dirs[dir]; ok {
		return m, nil
	}
	f, err := a.inner.OpenFile(ctx, dir, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	infos, err := f.Readdir(-1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	items, order := adaptiveNames(dir, infos)
	a.dirs[dir], a.order[dir] = items, order
	return items, nil
}

// adaptiveNames：电影.mkv 显示为 电影.m3u8；与同目录其他项重名时改用 电影.mkv.m3u8，
// 仍重名则追加序号。结果只取决于目录内容，因此列表与随后的访问始终一致。
func adaptiveNames(dir string, infos []fs.FileInfo) (map[string]item, []string) {
	short := func(name string) string {
		if ext := path.Ext(name); hls.IsVideo("x"+ext, 1<<30) {
			name = strings.TrimSuffix(name, ext)
		}
		return name + ".m3u8"
	}
	isVideo := func(fi fs.FileInfo) bool { return !fi.IsDir() && hls.IsVideo(sourceName(fi), fi.Size()) }

	taken, wanted := map[string]bool{}, map[string]int{} // 不区分大小写，照顾 Windows 与 macOS 客户端
	for _, fi := range infos {
		if isVideo(fi) {
			wanted[strings.ToLower(short(fi.Name()))]++
		} else {
			taken[strings.ToLower(fi.Name())] = true
		}
	}
	// 先占住没有冲突的短名，避免被冲突项的备用名抢走。
	for n, count := range wanted {
		if count == 1 && !taken[n] {
			taken[n] = true
		} else {
			wanted[n] = 0
		}
	}
	items, order := make(map[string]item, len(infos)), make([]string, 0, len(infos))
	for _, fi := range infos {
		if !isVideo(fi) {
			items[fi.Name()] = item{info: fi}
			order = append(order, fi.Name())
			continue
		}
		name := short(fi.Name())
		if wanted[strings.ToLower(name)] == 0 {
			name = fi.Name() + ".m3u8"
			for i := 2; taken[strings.ToLower(name)]; i++ {
				name = fmt.Sprintf("%s.%d.m3u8", fi.Name(), i)
			}
			taken[strings.ToLower(name)] = true
		}
		items[name] = item{info: playlistInfo{name: name, mod: fi.ModTime()}, video: path.Join(dir, fi.Name())}
		order = append(order, name)
	}
	return items, order
}

func (a *adaptiveFS) lookup(ctx context.Context, name string) (item, error) {
	name = path.Clean("/" + name)
	if name == "/" {
		fi, err := a.inner.Stat(ctx, name)
		return item{info: fi}, err
	}
	items, err := a.list(ctx, path.Dir(name))
	if err != nil {
		return item{}, err
	}
	it, ok := items[path.Base(name)]
	if !ok {
		return item{}, fs.ErrNotExist
	}
	return it, nil
}

func (a *adaptiveFS) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	it, err := a.lookup(ctx, name)
	return it.info, err
}

func (a *adaptiveFS) OpenFile(ctx context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND) != 0 {
		return nil, fs.ErrPermission
	}
	it, err := a.lookup(ctx, name)
	if err != nil {
		return nil, err
	}
	name = path.Clean("/" + name)
	switch {
	case it.video != "":
		return playlistFile{Reader: bytes.NewReader(blankPlaylist), info: it.info}, nil
	case it.info.IsDir():
		if _, err := a.list(ctx, name); err != nil {
			return nil, err
		}
		d := &navDir{info: it.info}
		for _, n := range a.order[name] {
			d.children = append(d.children, a.dirs[name][n].info)
		}
		return d, nil
	}
	return a.inner.OpenFile(ctx, name, flag, perm)
}

func (a *adaptiveFS) Mkdir(context.Context, string, os.FileMode) error { return fs.ErrPermission }
func (a *adaptiveFS) RemoveAll(context.Context, string) error          { return fs.ErrPermission }
func (a *adaptiveFS) Rename(context.Context, string, string) error     { return fs.ErrPermission }

// playlistInfo 是虚拟 .m3u8 的元数据；大小固定，见 hls.MasterSize。
type playlistInfo struct {
	name string
	mod  time.Time
}

func (p playlistInfo) Name() string       { return p.name }
func (p playlistInfo) Size() int64        { return hls.MasterSize }
func (p playlistInfo) Mode() fs.FileMode  { return 0o444 }
func (p playlistInfo) ModTime() time.Time { return p.mod }
func (p playlistInfo) IsDir() bool        { return false }
func (p playlistInfo) Sys() any           { return nil }

// ContentType 供 PROPFIND 使用，避免为了猜类型去读内容。
func (p playlistInfo) ContentType(context.Context) (string, error) { return hls.ContentType, nil }

var blankPlaylist = bytes.Repeat([]byte("\n"), hls.MasterSize)

// playlistFile 只用于查询属性；真正的内容由 serveMaster 生成。
type playlistFile struct {
	*bytes.Reader
	info fs.FileInfo
}

func (playlistFile) Close() error                       { return nil }
func (playlistFile) Write([]byte) (int, error)          { return 0, fs.ErrPermission }
func (playlistFile) Readdir(int) ([]fs.FileInfo, error) { return nil, fs.ErrInvalid }
func (p playlistFile) Stat() (fs.FileInfo, error)       { return p.info, nil }

// serveMaster 处理对虚拟 .m3u8 的读取；请求的不是虚拟播放列表时返回 false。
func (a *adaptiveFS) serveMaster(w http.ResponseWriter, r *http.Request, svc *Service, c Config, rebuild func(Config) *VFS, log *slog.Logger) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	prefix := Prefix + "/" + c.Slug
	it, err := a.lookup(r.Context(), strings.TrimPrefix(r.URL.Path, prefix))
	if err != nil || it.video == "" {
		return false
	}
	if r.Method == http.MethodHead { // 只问大小和类型，不必分析视频
		hls.ServePlaylist(w, r, blankPlaylist)
		return true
	}
	n, err := a.inner.resolve(it.video)
	if err != nil {
		return false
	}
	fi, err := a.inner.Stat(r.Context(), it.video)
	if err != nil {
		return false
	}
	src := hls.Source{
		Rich: true, // 外部播放器自己切换音轨和字幕
		Name: n.real,
		// 含客户端地址：两台设备看同一视频时各自转码，互不打断。含大小与修改时间：换片后重新分析。
		Key: strings.Join([]string{c.ID, c.hash, httpx.ClientIP(r), n.real, fmt.Sprint(fi.Size(), fi.ModTime().UnixNano())}, "\x00"),
		Open: func(ctx context.Context) (*os.File, error) {
			f, _, err := a.inner.inner.files.Open(ctx, a.inner.inner.sub, n.real)
			return f, toOSErr(err)
		},
		// 停用、删除、改密码、关闭该选项或移除该目录后，已发出的地址立即失效。
		Allowed: func(ctx context.Context) bool {
			cur, err := svc.Get(ctx, c.ID)
			if err != nil || !cur.Enabled || !cur.Adaptive || cur.hash != c.hash {
				return false
			}
			now, err := rebuild(cur).resolve(it.video)
			return err == nil && now.real == n.real
		},
	}
	body, err := svc.stream.Master(r.Context(), prefix+"/"+streamDir, src)
	switch {
	case err == nil:
		hls.ServePlaylist(w, r, body)
	case r.Context().Err() != nil:
	case errors.Is(err, fs.ErrNotExist):
		http.NotFound(w, r)
	case errors.Is(err, hls.ErrUnavailable), errors.Is(err, hls.ErrBusy):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	default:
		log.Warn("webdav adaptive playlist", "config", c.Slug, "path", it.video, "err", err)
		http.Error(w, "this video cannot be transcoded", http.StatusUnsupportedMediaType)
	}
	return true
}
