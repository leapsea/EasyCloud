package hls

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/easycloud/easycloud/internal/platform/errs"
	"github.com/easycloud/easycloud/internal/platform/httpx"
)

const (
	maxSubtitleJobs = 2                // 同时提取字幕的数量
	subtitleTimeout = 10 * time.Minute // 提取要读完整个文件，机械盘上的大片需要几分钟
	subtitleDir     = "subs"
)

// ErrNoSubtitle 表示没有这条文本字幕。
var ErrNoSubtitle = errors.New("no such text subtitle track")

// Tracks 列出已打开视频的音轨和字幕轨。调用方负责先完成授权。
func (s *Service) Tracks(ctx context.Context, f *os.File) (Tracks, error) {
	if err := s.Ready(); err != nil {
		return Tracks{}, err
	}
	return probeTracks(ctx, s.ffprobe, f)
}

// Subtitle 返回第 index 号流的 WebVTT。name 标识文件（通常是它的路径），与大小、修改时间
// 一起作为缓存键。一次读取就提取全部文本字幕，切换语言时不必重读。调用方负责先完成授权。
func (s *Service) Subtitle(ctx context.Context, name string, f *os.File, index int) ([]byte, error) {
	if err := s.Ready(); err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%d", name, fi.Size(), fi.ModTime().UnixNano())))
	dir := filepath.Join(s.dir, subtitleDir, hex.EncodeToString(h[:16]))
	if _, err := os.Stat(dir); err != nil {
		_, err, _ := s.group.Do("\x01"+dir, func() (any, error) {
			// 发起请求的人放弃后继续提取：其他人可能在等，下次打开也能直接使用。
			return nil, s.extract(context.WithoutCancel(ctx), f, dir)
		})
		if err != nil {
			return nil, err
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, strconv.Itoa(index)+".vtt"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoSubtitle
	}
	return b, err
}

// extract 把全部文本字幕写到 dir；先写临时目录再改名，dir 存在即代表完整。
func (s *Service) extract(ctx context.Context, f *os.File, dir string) (err error) {
	defer func() { // singleflight 会把 panic 抛到无法恢复的协程上
		if e := recover(); e != nil {
			err = fmt.Errorf("subtitle extraction panicked: %v", e)
		}
	}()
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, subtitleTimeout)
	defer cancel()
	select {
	case s.subJobs <- struct{}{}:
		defer func() { <-s.subJobs }()
	case <-s.stop:
		return ErrUnavailable
	case <-ctx.Done():
		return ctx.Err()
	}
	tracks, err := probeTracks(ctx, s.ffprobe, f)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), "tmp-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	args := []string{"-hide_banner", "-nostdin", "-v", "error"}
	args = append(append(args, InputArgs()...), "-i", "/dev/fd/3")
	n := 0
	for _, t := range tracks.Subtitles {
		if !t.Text {
			continue
		}
		n++
		args = append(args, "-map", "0:"+strconv.Itoa(t.Index), "-c:s", "webvtt", "-f", "webvtt", filepath.Join(tmp, strconv.Itoa(t.Index)+".vtt"))
	}
	if n > 0 {
		if _, err := f.Seek(0, 0); err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, s.ffmpeg, args...)
		cmd.ExtraFiles = []*os.File{f}
		errOut := &tail{}
		cmd.Stderr = errOut
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(errOut.buf.String()))
		}
	}
	return os.Rename(tmp, dir)
}

// sweepSubtitles 删除生成已久的字幕缓存，需要时重新提取。
func (s *Service) sweepSubtitles(now time.Time) {
	root := filepath.Join(s.dir, subtitleDir)
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > idleSession {
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
}

// WriteTracks 响应轨道列表请求。f 必须是调用方已完成授权后打开的文件。
func (s *Service) WriteTracks(w http.ResponseWriter, r *http.Request, f *os.File) error {
	t, err := s.Tracks(r.Context(), f)
	if err != nil {
		return trackError(err)
	}
	httpx.WriteJSON(w, http.StatusOK, t)
	return nil
}

// WriteSubtitle 响应 ?track=<流序号> 的 WebVTT 请求。
func (s *Service) WriteSubtitle(w http.ResponseWriter, r *http.Request, name string, f *os.File) error {
	index, err := strconv.Atoi(r.URL.Query().Get("track"))
	if err != nil || index < 0 {
		return errs.ErrInvalidInput.WithDetail("track must be a stream index")
	}
	b, err := s.Subtitle(r.Context(), name, f, index)
	if err != nil {
		return trackError(err)
	}
	w.Header().Set("Content-Type", vttType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-cache")
	_, _ = w.Write(b)
	return nil
}

const vttType = "text/vtt; charset=utf-8"

func trackError(err error) error {
	switch {
	case errors.Is(err, ErrNoSubtitle):
		return errs.ErrNotFound.WithDetail(err.Error())
	case errors.Is(err, ErrUnavailable):
		return errs.New(http.StatusServiceUnavailable, "TRANSCODER_UNAVAILABLE").WithDetail(err.Error())
	}
	return errs.ErrInvalidInput.WithDetail("cannot read the tracks of this file").Wrap(err)
}
