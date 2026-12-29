// Package hls 把一个视频实时转码成多码率 HLS，供只认地址、不会协商能力的客户端
// （WebDAV 播放器）使用：主列表列出 640p/1080p/2K 等档位，播放器自行选择；
// 分片在被请求时才转码，每个播放会话同一时刻只转一档。只使用 CPU 编码。
package hls

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	maxJobs     = 2                // 同时进行的转码数；超过时新请求返回 503
	aheadPause  = 15               // 超前播放位置这么多片（约 1 分钟）就挂起
	aheadResume = 8                // 降到这么多片时恢复
	waitAhead   = 4                // 目标离当前进度不超过这么多片就等待，否则从目标处重新开始
	keepBehind  = 30               // 播放位置之前保留的片数，供小幅回退
	idleStop    = time.Minute      // 无人请求这么久后结束转码进程（播放器已暂停或退出）
	idleFiles   = 10 * time.Minute // 之后删除已生成的分片
	idleSession = 12 * time.Hour   // 之后地址失效
	maxSessions = 500
	stealAfter  = 20 * time.Second // 名额用尽时，可以让出这么久没有请求的会话
	segTimeout  = 90 * time.Second // 等一个分片的上限
	tsOffset    = 2                // 时间戳统一后移（秒），避免从头播放时出现负时间戳而整体偏移
)

var (
	// ErrUnavailable 表示服务器上没有可用的 ffmpeg。
	ErrUnavailable = errors.New("ffmpeg with libx264 is not available")
	// ErrNoAudio 表示指定的流不是音轨。
	ErrNoAudio = errors.New("no such audio track")
	// ErrBusy 表示并发转码或会话数已达上限。
	ErrBusy = errors.New("too many concurrent transcodes")
)

// Source 描述一个播放会话的来源。
type Source struct {
	Key string // 同一客户端反复打开同一视频时复用会话
	// Owner 非空时表示同一时刻只会播放一个视频的播放器：打开下一个就结束上一个，立即让出名额。
	Owner string
	// Rich 为真时分片带上全部音轨，主列表列出文本字幕，由播放器自己切换（WebDAV）。
	Rich bool
	// Audio 非空时只转这一条音轨（流序号）；否则取默认音轨（见 PreferredAudio）。
	Audio *int
	// Name 标识原文件，作为字幕缓存键。
	Name string
	// Open 重新打开原文件。每次请求都会调用 Allowed，授权撤销后地址立即失效。
	Open    func(ctx context.Context) (*os.File, error)
	Allowed func(ctx context.Context) bool
}

type Service struct {
	dir string
	log *slog.Logger

	once            sync.Once
	ffmpeg, ffprobe string
	tonemap         bool

	group    singleflight.Group
	jobs     chan struct{} // 并发转码名额
	subJobs  chan struct{} // 并发字幕提取名额
	mu       sync.Mutex
	sessions map[string]*session // id -> 会话
	byKey    map[string]*session
	stop     chan struct{}
	stopOnce sync.Once
}

type session struct {
	id, key, dir string
	src          Source
	media        source

	turn chan struct{} // 容量 1：同一会话的分片请求依次处理，切换档位时不会互相打断

	mu   sync.Mutex
	used time.Time
	job  *job
	gone bool // 已移除，不能再启动转码
}

// New 创建服务。dir 只存放临时分片，启动时清空。
func New(dir string, log *slog.Logger) *Service {
	_ = os.RemoveAll(dir)
	s := &Service{dir: dir, log: log, jobs: make(chan struct{}, maxJobs), subJobs: make(chan struct{}, maxSubtitleJobs), sessions: map[string]*session{}, byKey: map[string]*session{}, stop: make(chan struct{})}
	go s.janitor()
	return s
}

// Close 结束所有转码进程并删除临时分片。
func (s *Service) Close() {
	s.stopOnce.Do(func() { close(s.stop) })
	s.mu.Lock()
	all := s.sessions
	s.sessions, s.byKey = map[string]*session{}, map[string]*session{}
	s.mu.Unlock()
	for _, ss := range all {
		ss.stopJob()
	}
	_ = os.RemoveAll(s.dir)
}

// Ready 检查 ffmpeg、ffprobe 与 libx264 是否可用。
func (s *Service) Ready() error {
	s.once.Do(func() {
		ff, err1 := exec.LookPath("ffmpeg")
		fp, err2 := exec.LookPath("ffprobe")
		if err1 != nil || err2 != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		enc, _ := exec.CommandContext(ctx, ff, "-hide_banner", "-encoders").Output()
		if !strings.Contains(string(enc), "libx264 ") {
			return
		}
		filters, _ := exec.CommandContext(ctx, ff, "-hide_banner", "-filters").Output()
		s.tonemap = strings.Contains(string(filters), " zscale ") && strings.Contains(string(filters), " tonemap ")
		s.ffmpeg, s.ffprobe = ff, fp
	})
	if s.ffmpeg == "" {
		return ErrUnavailable
	}
	return nil
}

// Tools 是服务器上可用的转码程序。
type Tools struct {
	FFmpeg, FFprobe string
	Tonemap         bool // 支持 HDR 转 SDR
}

// Tools 返回 ffmpeg 与 ffprobe；不可用时返回 ErrUnavailable。
func (s *Service) Tools() (Tools, error) {
	if err := s.Ready(); err != nil {
		return Tools{}, err
	}
	return Tools{FFmpeg: s.ffmpeg, FFprobe: s.ffprobe, Tonemap: s.tonemap}, nil
}

// Master 返回主列表。base 是会话地址前缀，最终地址为 <base>/<会话 id>/<档位>/index.m3u8。
func (s *Service) Master(ctx context.Context, base string, src Source) ([]byte, error) {
	if err := s.Ready(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	ss := s.byKey[src.Key]
	s.mu.Unlock()
	if ss == nil {
		// 播放器常同时发出多个探测请求，只分析一次。
		v, err, _ := s.group.Do(src.Key, func() (any, error) { return s.create(ctx, src) })
		if err != nil {
			return nil, err
		}
		ss = v.(*session)
	}
	if src.Owner != "" {
		s.dropOthers(ss)
	}
	ss.touch()
	return masterPlaylist(base+"/"+ss.id, ss.media), nil
}

func (s *Service) create(ctx context.Context, src Source) (*session, error) {
	f, err := src.Open(ctx)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	m, err := probe(ctx, s.ffprobe, f)
	if err != nil {
		return nil, err
	}
	t, err := probeTracks(ctx, s.ffprobe, f)
	if err != nil {
		return nil, err
	}
	switch {
	case src.Audio != nil:
		i := slices.IndexFunc(t.Audio, func(a Track) bool { return a.Index == *src.Audio })
		if i < 0 {
			return nil, ErrNoAudio
		}
		m.tracks = Tracks{Audio: t.Audio[i : i+1]}
		m.audio = true
	case src.Rich:
		m.tracks = richTracks(t)
	case len(t.Audio) > 0: // 只转默认音轨
		i := PreferredAudio(t.Audio)
		m.tracks = Tracks{Audio: t.Audio[i : i+1]}
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(b)
	ss := &session{id: id, key: src.Key, dir: filepath.Join(s.dir, id), src: src, media: m, turn: make(chan struct{}, 1), used: time.Now()}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sessions) >= maxSessions {
		return nil, ErrBusy
	}
	s.sessions[id], s.byKey[src.Key] = ss, ss
	return ss, nil
}

// ServeHTTP 提供 <会话 id>/<档位>/index.m3u8 与 <会话 id>/<档位>/<n>.ts。会话 id 是随机的
// 128 位值，本身就是访问凭证：很多播放器请求分片时不会带上 WebDAV 的账号密码。
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 3 {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	ss := s.sessions[parts[0]]
	s.mu.Unlock()
	if ss == nil {
		http.NotFound(w, r)
		return
	}
	if !ss.src.Allowed(r.Context()) {
		if r.Context().Err() == nil {
			s.drop(ss)
		}
		http.NotFound(w, r)
		return
	}
	if index, ok := subtitleRendition(parts[1]); ok && ss.media.hasSubtitle(index) {
		ss.touch()
		s.serveSubtitle(w, r, ss, index, parts[2])
		return
	}
	var v *Variant
	for i := range ss.media.variants {
		if ss.media.variants[i].id == parts[1] {
			v = &ss.media.variants[i]
		}
	}
	if v == nil {
		http.NotFound(w, r)
		return
	}
	ss.touch()
	w.Header().Set("Cache-Control", "no-store")
	if parts[2] == "index.m3u8" {
		ServePlaylist(w, r, mediaPlaylist(ss.media))
		return
	}
	num, isSeg := strings.CutSuffix(parts[2], ".ts")
	n, err := strconv.Atoi(num)
	if total, _ := ss.media.segments(); !isSeg || err != nil || n < 0 || n >= total {
		http.NotFound(w, r)
		return
	}
	f, err := s.segment(r.Context(), ss, *v, n)
	switch {
	case r.Context().Err() != nil:
		return // 播放器已放弃该请求（拖动、切换档位）
	case errors.Is(err, ErrBusy):
		w.Header().Set("Retry-After", "5")
		http.Error(w, "transcoder busy", http.StatusServiceUnavailable)
		return
	case err != nil:
		s.log.Warn("hls transcode failed", "variant", v.id, "segment", n, "err", err)
		http.Error(w, "transcode failed", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "video/mp2t")
	http.ServeContent(w, r, "", time.Time{}, f)
}

// ContentType 是 m3u8 的媒体类型。
const ContentType = "application/vnd.apple.mpegurl"

// ServePlaylist 输出一个 m3u8；支持 HEAD 和 Range（部分 WebDAV 客户端总是分段读取）。
func ServePlaylist(w http.ResponseWriter, r *http.Request, body []byte) {
	w.Header().Set("Content-Type", ContentType)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "", time.Time{}, strings.NewReader(string(body)))
}

func segPath(ss *session, v Variant, n int) string {
	return filepath.Join(ss.dir, v.id, fmt.Sprintf("%d.ts", n))
}

// segment 返回第 n 片；尚未生成时等待当前转码，或从该片重新开始。
func (s *Service) segment(ctx context.Context, ss *session, v Variant, n int) (*os.File, error) {
	path := segPath(ss, v, n)
	if f, err := os.Open(path); err == nil {
		ss.progress(v, n)
		return f, nil
	}
	select {
	case ss.turn <- struct{}{}:
		defer func() { <-ss.turn }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if f, err := os.Open(path); err == nil { // 排队期间已经生成
		ss.progress(v, n)
		return f, nil
	}
	j := ss.current()
	if !j.covers(v, n) {
		ss.stopJob()
		var err error
		if j, err = s.start(ctx, ss, v, n); err != nil {
			return nil, err
		}
	}
	ss.progress(v, n)
	deadline := time.NewTimer(segTimeout)
	defer deadline.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		done := false
		select {
		case <-j.done:
			done = true
		case <-tick.C:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return nil, errors.New("timed out waiting for a segment")
		}
		if f, err := os.Open(path); err == nil {
			return f, nil
		}
		if done {
			return nil, fmt.Errorf("ffmpeg ended without segment %d: %w", n, j.failure())
		}
	}
}

func (ss *session) touch() {
	ss.mu.Lock()
	ss.used = time.Now()
	ss.mu.Unlock()
}

func (ss *session) current() *job {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.job
}

// progress 记录播放位置，用于决定挂起、恢复和清理。
func (ss *session) progress(v Variant, n int) {
	if j := ss.current(); j != nil && j.variant.id == v.id {
		j.want(n)
	}
}

func (ss *session) stopJob() {
	ss.mu.Lock()
	j := ss.job
	ss.job = nil
	ss.mu.Unlock()
	if j != nil {
		j.kill()
	}
}

// slot 占用一个转码名额；用尽时结束最久没有请求的会话的转码，它再次请求时会接着转。
func (s *Service) slot() bool {
	select {
	case s.jobs <- struct{}{}:
		return true
	default:
	}
	s.mu.Lock()
	var oldest *session
	var since time.Time
	for _, ss := range s.sessions {
		ss.mu.Lock()
		if ss.job != nil && len(ss.turn) == 0 && time.Since(ss.used) > stealAfter && (oldest == nil || ss.used.Before(since)) {
			oldest, since = ss, ss.used
		}
		ss.mu.Unlock()
	}
	s.mu.Unlock()
	if oldest != nil {
		oldest.stopJob()
	}
	select {
	case s.jobs <- struct{}{}:
		return true
	default:
		return false
	}
}

// dropOthers 移除同一播放器之前打开的其他会话。
func (s *Service) dropOthers(keep *session) {
	var old []*session
	s.mu.Lock()
	for _, ss := range s.sessions {
		if ss != keep && ss.src.Owner == keep.src.Owner {
			old = append(old, ss)
		}
	}
	s.mu.Unlock()
	for _, ss := range old {
		s.drop(ss)
	}
}

func (s *Service) drop(ss *session) {
	ss.mu.Lock()
	ss.gone = true
	ss.mu.Unlock()
	s.mu.Lock()
	delete(s.sessions, ss.id)
	if s.byKey[ss.key] == ss {
		delete(s.byKey, ss.key)
	}
	s.mu.Unlock()
	ss.stopJob()
	_ = os.RemoveAll(ss.dir)
}

// janitor 定期结束无人观看的转码，并回收分片和会话。
func (s *Service) janitor() {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			s.sweep(time.Now())
		}
	}
}

func (s *Service) sweep(now time.Time) {
	defer func() {
		if e := recover(); e != nil {
			s.log.Error("hls cleanup panicked", "err", e)
		}
	}()
	s.sweepSubtitles(now)
	s.mu.Lock()
	all := make([]*session, 0, len(s.sessions))
	for _, ss := range s.sessions {
		all = append(all, ss)
	}
	s.mu.Unlock()
	for _, ss := range all {
		ss.mu.Lock()
		idle := now.Sub(ss.used)
		ss.mu.Unlock()
		if len(ss.turn) > 0 { // 有请求正在等待分片
			continue
		}
		switch {
		case idle > idleSession:
			s.drop(ss)
		case idle > idleFiles:
			ss.stopJob()
			_ = os.RemoveAll(ss.dir)
		case idle > idleStop:
			ss.stopJob()
		}
	}
}

// 分片里最多带的音轨数，避免异常文件拖垮转码。
const maxAudioTracks = 8

// richTracks 保留能放进自适应播放列表的轨道。
func richTracks(t Tracks) Tracks {
	audio := PreferredFirst(t.Audio) // 多数播放器默认播第一条
	out := Tracks{Audio: audio[:min(len(audio), maxAudioTracks)]}
	for _, s := range t.Subtitles {
		if s.Text {
			out.Subtitles = append(out.Subtitles, s)
		}
	}
	return out
}

func subtitleRendition(id string) (int, bool) {
	num, ok := strings.CutPrefix(id, "sub")
	index, err := strconv.Atoi(num)
	return index, ok && err == nil
}

func (m source) hasSubtitle(index int) bool {
	for _, t := range m.tracks.Subtitles {
		if t.Index == index {
			return true
		}
	}
	return false
}

// serveSubtitle 提供单个字幕轨的播放列表和整片的 WebVTT。
func (s *Service) serveSubtitle(w http.ResponseWriter, r *http.Request, ss *session, index int, file string) {
	switch file {
	case "index.m3u8":
		ServePlaylist(w, r, subtitlePlaylist(ss.media))
	case "s.vtt":
		f, err := ss.src.Open(r.Context())
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		b, err := s.Subtitle(r.Context(), ss.src.Name, f, index)
		if err != nil {
			s.log.Warn("hls subtitle failed", "track", index, "err", err)
			http.Error(w, "subtitle failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", vttType)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(withTimestampMap(b)))
	default:
		http.NotFound(w, r)
	}
}

// muxDelay 是 ffmpeg 的 MPEG-TS 复用器在 output_ts_offset 之外自带的起始延迟（秒，默认 max_delay 的两倍）。
const muxDelay = 1.4

// withTimestampMap 让字幕时间与分片对齐：原片 0 秒在分片里的时间戳是 tsOffset+muxDelay 秒（90kHz 时钟）。
func withTimestampMap(vtt []byte) []byte {
	return bytes.Replace(vtt, []byte("WEBVTT"), []byte(fmt.Sprintf("WEBVTT\nX-TIMESTAMP-MAP=MPEGTS:%d,LOCAL:00:00:00.000", int((tsOffset+muxDelay)*90000))), 1)
}
