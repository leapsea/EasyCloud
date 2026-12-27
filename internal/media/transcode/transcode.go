// Package transcode 在后台把视频转换成浏览器能直接播放的 MP4（H.264 + AAC），
// 保存在原片旁边，原片不变。编码本来就兼容时只更换封装，否则用 CPU 重新编码。
package transcode

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path"
	"runtime"
	"strconv"
	"strings"

	"github.com/easycloud/easycloud/internal/audit"
	"github.com/easycloud/easycloud/internal/media/hls"
	"github.com/easycloud/easycloud/internal/pathguard"
	"github.com/easycloud/easycloud/internal/platform/errs"
	"github.com/easycloud/easycloud/internal/platform/httpx"
	"github.com/easycloud/easycloud/internal/storage/app"
	"github.com/go-chi/chi/v5"
)

type Service struct {
	files  *app.FileService
	engine *hls.Service
	audit  *audit.Recorder
	log    *slog.Logger
}

func New(files *app.FileService, engine *hls.Service, rec *audit.Recorder, log *slog.Logger) *Service {
	return &Service{files: files, engine: engine, audit: rec, log: log}
}

func (s *Service) tools() (hls.Tools, error) {
	t, err := s.engine.Tools()
	if err != nil {
		return t, errs.ErrInvalidInput.WithDetail("transcoding needs ffmpeg with libx264 on the server")
	}
	return t, nil
}

func (s *Service) open(ctx context.Context, sub pathguard.Subject, raw string) (*os.File, pathguard.RelPath, Source, error) {
	t, err := s.tools()
	if err != nil {
		return nil, pathguard.RelPath{}, Source{}, err
	}
	f, e, err := s.files.Open(ctx, sub, raw)
	if err != nil {
		return nil, pathguard.RelPath{}, Source{}, err
	}
	p, err := pathguard.Parse(e.Path)
	if err != nil {
		f.Close()
		return nil, p, Source{}, errs.ErrInvalidPath
	}
	m, err := probe(ctx, t.FFprobe, f)
	if err != nil {
		f.Close()
		if ctx.Err() != nil {
			return nil, p, Source{}, ctx.Err()
		}
		return nil, p, Source{}, errs.ErrInvalidInput.WithDetail("not a video that can be transcoded").Wrap(err)
	}
	return f, p, m, nil
}

// Validate 在创建任务时立即报告参数、权限和格式问题，而不是排队数小时之后。
func (s *Service) Validate(ctx context.Context, sub pathguard.Subject, raw string, o Options) error {
	if err := o.validate(); err != nil {
		return err
	}
	f, p, m, err := s.open(ctx, sub, raw)
	if err != nil {
		return err
	}
	f.Close()
	if m, err = o.selectAudio(m); err != nil {
		return err
	}
	if err := s.files.ProbeUploadDir(ctx, sub, p.Parent().Display()); err != nil {
		return err
	}
	return s.files.CheckQuota(ctx, sub, p, o.estimate(m, false))
}

// Transcode 执行转换并返回新文件的路径。进度按“已处理时长占比 × 原片大小”上报。
func (s *Service) Transcode(ctx context.Context, sub pathguard.Subject, raw string, o Options) (string, error) {
	t, err := s.tools()
	if err != nil {
		return "", err
	}
	f, src, m, err := s.open(ctx, sub, raw)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if m, err = o.selectAudio(m); err != nil {
		return "", err
	}
	name := strings.TrimSuffix(src.Name(), path.Ext(src.Name())) + ".mp4"
	dst, err := src.Parent().Join(name)
	if err != nil {
		return "", errs.ErrInvalidPath
	}
	copied := o.copyVideo(m)
	out, err := s.files.CreateWith(ctx, sub, dst.Display(), o.estimate(m, false), app.ConflictRename, func(tmp *os.File) error {
		prog := &progress{ctx: ctx, duration: m.Duration, size: m.size}
		err := s.run(ctx, t.FFmpeg, o.args(m, t, outputPath(tmp), false), f, tmp, prog)
		if err != nil && copied && ctx.Err() == nil {
			// 个别文件（时间戳缺失等）无法直接换封装，重新编码通常可以成功。
			s.log.Info("remux failed, re-encoding", "path", src.Display(), "err", err)
			copied = false
			err = s.run(ctx, t.FFmpeg, o.args(m, t, outputPath(tmp), true), f, tmp, prog)
		}
		return err
	})
	if err != nil {
		return "", err
	}
	mode := "h264"
	if copied {
		mode = "copy"
	}
	s.audit.Record(audit.Entry{UserID: sub.UserID, Username: sub.Username, Action: "file.transcode", Path: out.Path, Detail: src.Display() + " (" + mode + ")"})
	return out.Path, nil
}

// outputPath 让 ffmpeg 写入已经打开的临时文件。Linux 上 /dev/fd/4 会重新打开同一文件，
// 可以随意定位；其他系统的 /dev/fd 与父进程共享读写位置，会弄乱 faststart，因此用真实路径。
func outputPath(tmp *os.File) string {
	if runtime.GOOS == "linux" {
		return "/dev/fd/4"
	}
	return tmp.Name()
}

func (s *Service) run(ctx context.Context, bin string, args []string, in, out *os.File, p *progress) error {
	// 非 Linux 系统上子进程与这里共享读写位置，之前的分析已经移动过它。
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.ExtraFiles = []*os.File{in, out}
	var stderr bytes.Buffer
	cmd.Stderr = &limited{&stderr}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	lowerPriority(cmd.Process.Pid) // 让位给在线播放和文件服务
	for sc := bufio.NewScanner(stdout); sc.Scan(); {
		if v, ok := strings.CutPrefix(sc.Text(), "out_time_us="); ok {
			if us, err := strconv.ParseFloat(v, 64); err == nil {
				p.at(us / 1e6)
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if i := strings.LastIndexByte(msg, '\n'); i >= 0 {
			msg = msg[i+1:]
		}
		return fmt.Errorf("ffmpeg: %w: %s", err, msg)
	}
	return nil
}

// limited 只保留错误输出的末尾。
type limited struct{ buf *bytes.Buffer }

func (l *limited) Write(p []byte) (int, error) {
	l.buf.Write(p)
	if over := l.buf.Len() - 4096; over > 0 {
		l.buf.Next(over)
	}
	return len(p), nil
}

type progress struct {
	ctx      context.Context
	duration float64
	size     int64
	done     int64
}

func (p *progress) at(seconds float64) {
	if p.duration <= 0 || seconds <= 0 {
		return
	}
	n := int64(min(1, seconds/p.duration) * float64(p.size))
	app.ReportProgress(p.ctx, n-p.done) // 重新编码时进度会从头计算，因此允许为负
	p.done = n
}

// Mount 注册接口（调用方负责登录校验）。
//
//	GET /files/transcode?path= -> 原片参数，以及默认选项下能否直接换封装
//	GET /files/tracks?path= -> 音轨与字幕轨
//	GET /files/subtitle?path=&track= -> 某条文本字幕的 WebVTT
//	GET /files/hls?path=&client=&audio= -> 供网页播放器使用的实时转码主列表
//	GET /files/hls/<会话>/<档位>/... -> 分片
func Mount(r chi.Router, s *Service, log *slog.Logger) {
	r.Get("/files/transcode", httpx.Handler(s.info).With(log))
	r.Get("/files/tracks", httpx.Handler(s.tracks).With(log))
	r.Get("/files/subtitle", httpx.Handler(s.subtitle).With(log))
	r.Get("/files/hls", httpx.Handler(s.live).With(log))
	r.Handle(livePrefix+"/*", http.StripPrefix("/api"+livePrefix, s.engine))
}

const livePrefix = "/files/hls"

func (s *Service) info(w http.ResponseWriter, r *http.Request) error {
	f, _, m, err := s.open(r.Context(), httpx.Subject(r), r.URL.Query().Get("path"))
	if err != nil {
		return err
	}
	f.Close()
	var o Options
	audio := true
	for _, a := range m.audio {
		audio = audio && o.copyAudio(a)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"source": m, "copyVideo": o.copyVideo(m), "copyAudio": audio})
	return nil
}

func (s *Service) tracks(w http.ResponseWriter, r *http.Request) error {
	f, _, err := s.files.Open(r.Context(), httpx.Subject(r), r.URL.Query().Get("path"))
	if err != nil {
		return err
	}
	defer f.Close()
	return s.engine.WriteTracks(w, r, f)
}

func (s *Service) subtitle(w http.ResponseWriter, r *http.Request) error {
	f, e, err := s.files.Open(r.Context(), httpx.Subject(r), r.URL.Query().Get("path"))
	if err != nil {
		return err
	}
	defer f.Close()
	return s.engine.WriteSubtitle(w, r, e.Path, f)
}

// live 返回多码率主列表；分片在播放到时才转码，不生成文件。
func (s *Service) live(w http.ResponseWriter, r *http.Request) error {
	sub, q := httpx.Subject(r), r.URL.Query()
	e, err := s.files.Stat(r.Context(), sub, q.Get("path"))
	if err != nil {
		return err
	}
	if e.IsDir {
		return errs.ErrInvalidInput.WithDetail("not a file")
	}
	client := q.Get("client") // 区分同一用户的多个标签页，避免互相打断
	if len(client) > 40 {
		return errs.ErrInvalidInput.WithDetail("client is too long")
	}
	var audio *int // 不带时用第一条音轨
	if v := q.Get("audio"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return errs.ErrInvalidInput.WithDetail("audio must be a stream index")
		}
		audio = &n
	}
	body, err := s.engine.Master(r.Context(), "/api"+livePrefix, hls.Source{
		Audio: audio,
		Name:  e.Path,
		Key:   strings.Join([]string{"web", sub.UserID, client, e.Path, fmt.Sprint(e.Size, e.ModTime.UnixNano()), q.Get("audio")}, "\x00"),
		Owner: strings.Join([]string{"web", sub.UserID, client}, "\x00"),
		Open: func(ctx context.Context) (*os.File, error) {
			f, _, err := s.files.Open(ctx, sub, e.Path)
			return f, err
		},
		// 取消授权、移动或删除文件后立即停止。
		Allowed: func(ctx context.Context) bool {
			_, err := s.files.Stat(ctx, sub, e.Path)
			return err == nil
		},
	})
	switch {
	case err == nil:
	case r.Context().Err() != nil:
		return nil
	case errors.Is(err, hls.ErrUnavailable), errors.Is(err, hls.ErrBusy):
		return errs.New(http.StatusServiceUnavailable, "TRANSCODER_UNAVAILABLE").WithDetail(err.Error())
	default:
		return errs.ErrInvalidInput.WithDetail("not a video that can be transcoded").Wrap(err)
	}
	s.audit.Record(audit.Entry{UserID: sub.UserID, Username: sub.Username, Action: "file.download", Path: e.Path, Detail: "play (transcoded)", IP: httpx.ClientIP(r)})
	hls.ServePlaylist(w, r, body)
	return nil
}
