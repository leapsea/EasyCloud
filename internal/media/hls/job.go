package hls

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// job 是一个 ffmpeg 进程：把某一档从第 first 片起依次写到磁盘。
type job struct {
	variant Variant
	dir     string
	first   int
	cmd     *exec.Cmd
	done    chan struct{} // 进程退出后关闭

	mu     sync.Mutex
	next   int // 下一个尚未完成的分片
	wanted int // 播放器最近请求的分片
	paused bool
	ended  bool
	err    error
}

// tail 只保留 ffmpeg 错误输出的末尾。
type tail struct{ buf bytes.Buffer }

func (t *tail) Write(p []byte) (int, error) {
	t.buf.Write(p)
	if over := t.buf.Len() - 2048; over > 0 {
		t.buf.Next(over)
	}
	return len(p), nil
}

func (s *Service) start(ctx context.Context, ss *session, v Variant, n int) (*job, error) {
	if !s.slot() {
		return nil, ErrBusy
	}
	release := func() { <-s.jobs }
	f, err := ss.src.Open(ctx)
	if err != nil {
		release()
		return nil, err
	}
	defer f.Close() // 子进程持有自己的副本
	dir := filepath.Join(ss.dir, v.id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		release()
		return nil, err
	}
	// 清掉该位置之后的旧分片，之后“文件存在”就等于“本次已写完”。
	if old, err := os.ReadDir(dir); err == nil {
		for _, e := range old {
			if i, ok := segIndex(e.Name()); !ok || i >= n {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	j := &job{variant: v, dir: dir, first: n, next: n, wanted: n, done: make(chan struct{})}
	errOut := &tail{}
	j.cmd = exec.Command(s.ffmpeg, transcodeArgs(ss.media, v, n, s.tonemap)...) // 生命周期跟随会话，不跟随单个请求
	j.cmd.Dir = dir
	j.cmd.ExtraFiles = []*os.File{f}
	j.cmd.Stderr = errOut
	if err := j.cmd.Start(); err != nil {
		release()
		return nil, err
	}
	ss.mu.Lock()
	gone := ss.gone
	if !gone {
		ss.job = j
	}
	ss.mu.Unlock()
	go func() {
		err := j.cmd.Wait()
		if err != nil {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(errOut.buf.String()))
		}
		j.mu.Lock()
		j.ended, j.err = true, err
		j.mu.Unlock()
		release() // 先归还名额再通知，切换档位时紧接着就要重新占用
		close(j.done)
	}()
	if gone { // 启动期间会话已被移除
		j.kill()
		_ = os.RemoveAll(ss.dir)
		return nil, errors.New("session was closed")
	}
	go j.watch()
	s.log.Debug("hls transcode started", "variant", v.id, "segment", n)
	return j, nil
}

func segIndex(name string) (int, bool) {
	num, ok := strings.CutSuffix(name, ".ts")
	i, err := strconv.Atoi(num)
	return i, ok && err == nil
}

// ToneMap 把 HDR 画面转换为普通（SDR BT.709）画面，需要 Tools.Tonemap 为真。
const ToneMap = "zscale=t=linear:npl=100,format=gbrpf32le,zscale=p=bt709,tonemap=hable:desat=0,zscale=t=bt709:m=bt709:r=tv"

// transcodeArgs 生成从第 n 片开始的转码参数。
func transcodeArgs(m source, v Variant, n int, tonemap bool) []string {
	seg := m.rate.segmentSeconds()
	at := float64(n) * seg
	frames := strconv.Itoa(m.rate.framesPerSegment())
	fps := fmt.Sprintf("%d/%d", m.rate.num, m.rate.den)

	var vf []string
	if m.interlaced {
		vf = append(vf, "yadif=deint=interlaced")
	}
	// 帧率固定且从 0 开始补齐，保证每片帧数一致；先丢帧再缩放可以省 CPU。
	vf = append(vf, "fps="+fps+":start_time=0", fmt.Sprintf("scale=%d:%d", v.Width, v.Height), "setsar=1")
	if m.hdr && tonemap {
		vf = append(vf, ToneMap)
	}
	// 画面比容器时长短时用最后一帧补足，列表里承诺的每一片都要存在。
	vf = append(vf, "format=yuv420p", "tpad=stop_mode=clone:stop=-1")

	args := []string{"-hide_banner", "-nostdin", "-v", "error"}
	args = append(args, InputArgs()...)
	args = append(args,
		"-ss", fmt.Sprintf("%.6f", at), "-i", "/dev/fd/3",
		"-t", fmt.Sprintf("%.6f", max(0.1, m.duration-at)),
		"-map", "0:V:0")
	args = append(args, audioMaps(m)...)
	// 固定只取第一条音轨的写法：args = append(args, "-map", "0:a:0?")
	args = append(args, "-sn", "-dn", "-map_metadata", "-1", "-map_chapters", "-1",
		"-vf", strings.Join(vf, ","),
		"-c:v", "libx264", "-preset", "veryfast", "-profile:v", "high", "-crf", "23",
		"-maxrate", strconv.Itoa(v.maxrate), "-bufsize", strconv.Itoa(v.maxrate*2),
		"-g", frames, "-keyint_min", frames, "-sc_threshold", "0", "-flags:v", "+cgop",
		"-af", "aresample=async=1:first_pts=0", "-c:a", "aac", "-ac", "2", "-ar", "48000", "-b:a", strconv.Itoa(audioRate),
		"-output_ts_offset", fmt.Sprintf("%.6f", at+tsOffset), "-max_muxing_queue_size", "4096",
		// 每个关键帧处切片：关键帧间隔正好是一片，hls_time 取小值避免舍入误差漏切。
		"-f", "hls", "-hls_time", "1", "-hls_list_size", "2", "-hls_flags", "temp_file",
		"-start_number", strconv.Itoa(n), "-hls_segment_filename", "%d.ts", "run.m3u8")
	return args
}

// covers 判断第 n 片是否会由当前进程很快产出。
func (j *job) covers(v Variant, n int) bool {
	if j == nil || j.variant.id != v.id {
		return false
	}
	j.advance()
	j.mu.Lock()
	defer j.mu.Unlock()
	return !j.ended && n >= j.next && n <= j.next+waitAhead
}

// advance 按磁盘上已完成的文件推进进度。
func (j *job) advance() {
	j.mu.Lock()
	defer j.mu.Unlock()
	for {
		if _, err := os.Stat(filepath.Join(j.dir, strconv.Itoa(j.next)+".ts")); err != nil {
			return
		}
		j.next++
	}
}

func (j *job) want(n int) {
	j.mu.Lock()
	j.wanted = n
	j.mu.Unlock()
	j.balance()
}

// balance 让转码只领先播放位置有限的距离，避免占满 CPU 和磁盘。
func (j *job) balance() {
	j.advance()
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.ended {
		return
	}
	ahead := j.next - j.wanted
	if !j.paused && ahead > aheadPause {
		pause(j.cmd.Process, true)
		j.paused = true
	} else if j.paused && ahead < aheadResume {
		pause(j.cmd.Process, false)
		j.paused = false
	}
}

func (j *job) watch() {
	defer func() { _ = recover() }() // 只影响节流，不能拖垮服务
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-j.done:
			return
		case <-t.C:
			j.balance()
			j.prune()
		}
	}
}

// prune 删除播放位置之前较早的分片。
func (j *job) prune() {
	j.mu.Lock()
	limit := j.wanted - keepBehind
	j.mu.Unlock()
	if limit <= 0 {
		return
	}
	entries, err := os.ReadDir(j.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if i, ok := segIndex(e.Name()); ok && i < limit {
			_ = os.Remove(filepath.Join(j.dir, e.Name()))
		}
	}
}

func (j *job) failure() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.err != nil {
		return j.err
	}
	return errors.New("no output")
}

// kill 结束进程并等它退出；SIGKILL 对挂起中的进程同样有效。
func (j *job) kill() {
	_ = j.cmd.Process.Kill()
	<-j.done
}

// audioMaps 默认只取第一条音轨；带全部音轨时保留语言标记，播放器才能区分。
func audioMaps(m source) []string {
	if len(m.tracks.Audio) == 0 {
		return []string{"-map", "0:a:0?"}
	}
	var out []string
	for i, a := range m.tracks.Audio {
		out = append(out, "-map", "0:"+strconv.Itoa(a.Index))
		if a.Language != "" {
			out = append(out, fmt.Sprintf("-metadata:s:a:%d", i), "language="+iso639_2(a.Language))
		}
	}
	return out
}

// iso639_2：MPEG-TS 的语言描述符只接受三字母代码。
func iso639_2(lang string) string {
	best := lang
	for three, two := range languages {
		if two == lang && (best == lang || three < best) {
			best = three
		}
	}
	return best
}
