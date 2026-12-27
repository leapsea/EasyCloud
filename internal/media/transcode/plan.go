package transcode

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/easycloud/easycloud/internal/media/hls"
	"github.com/easycloud/easycloud/internal/platform/errs"
)

// Options 的零值表示“与源片相同”。
type Options struct {
	Height       int   `json:"height,omitempty"`       // 分辨率上限（按 16:9 画框计，如 1080 即 1920×1080），不放大
	VideoBitrate int64 `json:"videoBitrate,omitempty"` // bit/s
	FPS          int   `json:"fps,omitempty"`          // 帧率上限
	AudioBitrate int64 `json:"audioBitrate,omitempty"` // bit/s，每条音轨
	AudioTracks  []int `json:"audioTracks,omitempty"`  // 要保留的音轨流序号；空表示全部
}

func (o Options) validate() error {
	switch {
	case o.Height != 0 && (o.Height < 144 || o.Height > 4320):
		return errs.ErrInvalidInput.WithDetail("height must be 144..4320")
	case o.VideoBitrate != 0 && (o.VideoBitrate < 100_000 || o.VideoBitrate > 200_000_000):
		return errs.ErrInvalidInput.WithDetail("videoBitrate must be 100000..200000000")
	case o.FPS != 0 && (o.FPS < 10 || o.FPS > 120):
		return errs.ErrInvalidInput.WithDetail("fps must be 10..120")
	case o.AudioBitrate != 0 && (o.AudioBitrate < 32_000 || o.AudioBitrate > 640_000):
		return errs.ErrInvalidInput.WithDetail("audioBitrate must be 32000..640000")
	case len(o.AudioTracks) > 64:
		return errs.ErrInvalidInput.WithDetail("too many audioTracks")
	}
	return nil
}

// selectAudio 只保留选中的音轨（按原片顺序）；序号必须是该文件的音轨。
func (o Options) selectAudio(m Source) (Source, error) {
	if len(o.AudioTracks) == 0 {
		m.audio = m.preferredFirst(m.audio)
		return m, nil
	}
	var kept []audioTrack
	for _, a := range m.audio {
		if slices.Contains(o.AudioTracks, a.index) {
			kept = append(kept, a)
		}
	}
	unique := slices.Compact(slices.Sorted(slices.Values(o.AudioTracks)))
	if len(kept) != len(unique) {
		return m, errs.ErrInvalidInput.WithDetail("audioTracks contains a stream that is not an audio track")
	}
	m.audio = m.preferredFirst(kept)
	return m, nil
}

// preferredFirst 把默认音轨排到最前，浏览器直接播放 MP4 时听到的就是它。
func (m Source) preferredFirst(audio []audioTrack) []audioTrack {
	var infos []hls.Track
	for _, a := range audio {
		if i := slices.IndexFunc(m.AudioTracks, func(t hls.Track) bool { return t.Index == a.index }); i >= 0 {
			infos = append(infos, m.AudioTracks[i])
		}
	}
	if len(infos) != len(audio) || len(audio) == 0 {
		return audio
	}
	i := hls.PreferredAudio(infos)
	out := append([]audioTrack{audio[i]}, audio[:i]...)
	return append(out, audio[i+1:]...)
}

// size 返回输出宽高；ok 为 false 表示不需要缩放。
func (o Options) size(m Source) (w, h int, ok bool) {
	if o.Height == 0 {
		return 0, 0, false
	}
	bw, bh := float64(o.Height)*16/9, float64(o.Height)
	if m.Height > m.Width { // 竖屏视频宽高互换
		bw, bh = bh, bw
	}
	scale := math.Min(bw/float64(m.Width), bh/float64(m.Height))
	if scale >= 1 {
		return 0, 0, false
	}
	even := func(v float64) int { return max(2, int(math.Round(v/2))*2) }
	return even(float64(m.Width) * scale), even(float64(m.Height) * scale), true
}

// copyVideo：所有浏览器都能解码的 H.264 8-bit 4:2:0，且没有要求改变画面时，
// 视频流原样放进 MP4，画质无损，只需几秒到几分钟。
func (o Options) copyVideo(m Source) bool {
	if m.VideoCodec != "h264" || (m.PixFmt != "yuv420p" && m.PixFmt != "yuvj420p") || m.interlaced {
		return false
	}
	_, _, scaled := o.size(m)
	return !scaled && !o.limitsFPS(m) && (o.VideoBitrate == 0 || o.VideoBitrate >= m.VideoRate)
}

func (o Options) limitsFPS(m Source) bool { return o.FPS > 0 && m.FPS > float64(o.FPS)+0.1 }

func (o Options) copyAudio(a audioTrack) bool {
	ok := a.codec == "mp3" || (a.codec == "aac" && (a.profile == "LC" || a.profile == "HE-AAC" || a.profile == ""))
	return ok && (o.AudioBitrate == 0 || (a.rate > 0 && a.rate <= o.AudioBitrate))
}

// audioRate：默认沿用源码率；无损或高码率音轨转成 AAC 时以每声道 128 kbps 封顶，再高没有听感差别。
func (o Options) audioRate(a audioTrack) int64 {
	if o.AudioBitrate > 0 {
		return o.AudioBitrate
	}
	limit := int64(min(a.channels, 6)) * 128_000
	if a.rate == 0 {
		return limit * 3 / 4
	}
	return min(max(a.rate, 64_000), limit)
}

// videoRate：高于源码率没有意义，因此以源码率封顶。
func (o Options) videoRate(m Source) int64 {
	r := m.VideoRate
	if o.VideoBitrate > 0 && (r == 0 || o.VideoBitrate < r) {
		r = o.VideoBitrate
	}
	return max(r, 100_000)
}

// estimate 估算输出大小，用于提前检查配额。
func (o Options) estimate(m Source, reencode bool) int64 {
	if o.copyVideo(m) && !reencode {
		return m.size
	}
	total := o.videoRate(m)
	for _, a := range m.audio {
		total += o.audioRate(a)
	}
	return int64(float64(total) / 8 * m.Duration)
}

// args 生成 ffmpeg 参数。输入是 fd 3；reencode 强制重新编码视频。
func (o Options) args(m Source, t hls.Tools, out string, reencode bool) []string {
	args := []string{"-hide_banner", "-nostdin", "-v", "error", "-nostats", "-progress", "pipe:1", "-fflags", "+genpts"}
	args = append(args, hls.InputArgs()...)
	args = append(args, "-i", "/dev/fd/3", "-map", "0:"+strconv.Itoa(m.index))
	for _, a := range m.audio {
		args = append(args, "-map", "0:"+strconv.Itoa(a.index))
	}
	for _, s := range m.subtitles {
		args = append(args, "-map", "0:"+strconv.Itoa(s.Index))
	}
	// MP4 不保存 title 标签，写进 handler_name 才能区分同一语言的多条字幕。
	for i, s := range m.subtitles {
		if s.Title != "" {
			args = append(args, "-metadata:s:s:"+strconv.Itoa(i), "handler_name="+s.Title)
		}
	}
	// 原默认标记可能在别的音轨上，指定排在最前的那条。
	if len(m.audio) > 1 {
		for i := range m.audio {
			d := "0"
			if i == 0 {
				d = "default"
			}
			args = append(args, "-disposition:a:"+strconv.Itoa(i), d)
		}
	}
	if o.copyVideo(m) && !reencode {
		args = append(args, "-c:v", "copy")
	} else {
		rate := o.videoRate(m)
		args = append(args, "-vf", strings.Join(o.filters(m, t.Tonemap), ","),
			"-c:v", "libx264", "-preset", "faster", "-profile:v", "high",
			"-b:v", strconv.FormatInt(rate, 10), "-maxrate", strconv.FormatInt(rate*3/2, 10), "-bufsize", strconv.FormatInt(rate*3, 10),
			"-force_key_frames", "expr:gte(t,n_forced*4)") // 每 4 秒一个关键帧，拖动更跟手
	}
	for i, a := range m.audio {
		n := strconv.Itoa(i)
		if o.copyAudio(a) {
			args = append(args, "-c:a:"+n, "copy")
			continue
		}
		args = append(args, "-c:a:"+n, "aac", "-b:a:"+n, strconv.FormatInt(o.audioRate(a), 10))
		if a.channels > 6 {
			args = append(args, "-ac:a:"+n, "6")
		}
	}
	return append(args, "-c:s", "mov_text", "-max_muxing_queue_size", "4096", "-movflags", "+faststart", "-f", "mp4", "-y", out)
}

func (o Options) filters(m Source, tonemap bool) []string {
	var vf []string
	if m.interlaced {
		vf = append(vf, "yadif=deint=interlaced")
	}
	if o.limitsFPS(m) {
		vf = append(vf, "fps="+strconv.Itoa(o.FPS))
	}
	if w, h, ok := o.size(m); ok {
		vf = append(vf, fmt.Sprintf("scale=%d:%d", w, h), "setsar=1")
	} else {
		vf = append(vf, "scale=trunc(iw/2)*2:trunc(ih/2)*2") // yuv420p 要求偶数宽高
	}
	if m.HDR && tonemap {
		vf = append(vf, hls.ToneMap)
	}
	return append(vf, "format=yuv420p")
}
