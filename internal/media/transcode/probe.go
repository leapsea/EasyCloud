package transcode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/easycloud/easycloud/internal/media/hls"
)

const probeTimeout = 20 * time.Second

var errNoVideo = errors.New("no playable video stream")

// Source 是原片的主要参数，也用于在对话框里展示“与源片相同”具体是多少。
type Source struct {
	Container  string  `json:"container"`
	Duration   float64 `json:"duration"`
	Width      int     `json:"width"` // 实际显示的宽高（已计入旋转与像素宽高比）
	Height     int     `json:"height"`
	FPS        float64 `json:"fps"`
	VideoCodec string  `json:"videoCodec"`
	PixFmt     string  `json:"pixFmt"`
	VideoRate  int64   `json:"videoBitrate"` // bit/s，原片未注明时为估算值
	HDR        bool    `json:"hdr"`
	AudioCodec string  `json:"audioCodec,omitempty"` // 第一条音轨
	AudioRate  int64   `json:"audioBitrate,omitempty"`

	// AudioTracks 供对话框勾选要保留的音轨。
	AudioTracks []hls.Track `json:"audioTracks,omitempty"`

	index      int // 视频流序号
	interlaced bool
	square     bool // 方形像素
	audio      []audioTrack
	subtitles  []hls.Track // 可转换为 MP4 文本字幕的流
	size       int64
}

type audioTrack struct {
	index, channels int
	codec, profile  string
	rate            int64
}

// probe 通过 /dev/fd/3 分析已打开的文件，路径不会离开受限的目录句柄。
func probe(ctx context.Context, bin string, f *os.File) (Source, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	args := append([]string{"-v", "error"}, hls.InputArgs()...)
	cmd := exec.CommandContext(ctx, bin, append(args, "-print_format", "json", "-show_format", "-show_streams", "/dev/fd/3")...)
	cmd.ExtraFiles = []*os.File{f}
	out, err := cmd.Output()
	if err != nil {
		return Source{}, fmt.Errorf("ffprobe: %w", err)
	}
	var p struct {
		Format struct {
			Name     string `json:"format_name"`
			Duration string `json:"duration"`
			BitRate  string `json:"bit_rate"`
		} `json:"format"`
		Streams []struct {
			Index         int               `json:"index"`
			Type          string            `json:"codec_type"`
			Codec         string            `json:"codec_name"`
			Profile       string            `json:"profile"`
			Width         int               `json:"width"`
			Height        int               `json:"height"`
			SAR           string            `json:"sample_aspect_ratio"`
			PixFmt        string            `json:"pix_fmt"`
			AvgFrameRate  string            `json:"avg_frame_rate"`
			RFrameRate    string            `json:"r_frame_rate"`
			ColorTransfer string            `json:"color_transfer"`
			FieldOrder    string            `json:"field_order"`
			BitRate       string            `json:"bit_rate"`
			Channels      int               `json:"channels"`
			Tags          map[string]string `json:"tags"`
			Disposition   hls.Disposition   `json:"disposition"`
			SideData      []struct {
				Rotation float64 `json:"rotation"`
			} `json:"side_data_list"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &p); err != nil {
		return Source{}, fmt.Errorf("ffprobe: %w", err)
	}
	m := Source{Container: p.Format.Name, index: -1}
	m.Duration, _ = strconv.ParseFloat(p.Format.Duration, 64)
	var audioTotal int64
	for _, st := range p.Streams {
		rate := toInt(st.BitRate)
		for k, v := range st.Tags { // MKV 不在流参数里写码率，mkvmerge 记录在 BPS 标签中
			if rate == 0 && (k == "BPS" || strings.HasPrefix(k, "BPS-")) {
				rate = toInt(v)
			}
		}
		switch {
		case st.Type == "audio" && st.Channels > 0:
			m.audio = append(m.audio, audioTrack{index: st.Index, channels: st.Channels, codec: st.Codec, profile: st.Profile, rate: rate})
			m.AudioTracks = append(m.AudioTracks, hls.NewTrack(st.Index, st.Codec, st.Channels, st.Tags, st.Disposition))
			audioTotal += rate
			if m.AudioCodec == "" {
				m.AudioCodec, m.AudioRate = st.Codec, rate
			}
		// case st.Type == "subtitle" && textSubs[st.Codec]: m.subtitles = append(m.subtitles, st.Index)
		case st.Type == "subtitle":
			// 图形字幕（PGS、VobSub）放不进 MP4。
			if t := hls.NewTrack(st.Index, st.Codec, 0, st.Tags, st.Disposition); t.Text {
				m.subtitles = append(m.subtitles, t)
			}
		case st.Type == "video" && st.Disposition.AttachedPic == 0 && m.index < 0 && st.Width > 0 && st.Height > 0:
			m.index, m.VideoCodec, m.PixFmt, m.VideoRate = st.Index, st.Codec, st.PixFmt, rate
			if m.FPS = ratio(st.AvgFrameRate, "/"); m.FPS == 0 {
				m.FPS = ratio(st.RFrameRate, "/")
			}
			m.HDR = st.ColorTransfer == "smpte2084" || st.ColorTransfer == "arib-std-b67"
			m.interlaced = st.FieldOrder != "" && st.FieldOrder != "progressive" && st.FieldOrder != "unknown"
			w, h, sar := float64(st.Width), float64(st.Height), ratio(st.SAR, ":")
			m.square = sar == 0 || sar == 1
			if !m.square {
				w *= sar
			}
			for _, sd := range st.SideData {
				if int(math.Abs(sd.Rotation))%180 == 90 {
					w, h = h, w
				}
			}
			m.Width, m.Height = int(math.Round(w)), int(math.Round(h))
		}
	}
	if m.index < 0 {
		return Source{}, errNoVideo
	}
	if fi, err := f.Stat(); err == nil {
		m.size = fi.Size()
	}
	if m.VideoRate == 0 { // 用总码率减去音频估算
		total := toInt(p.Format.BitRate)
		if total == 0 && m.Duration > 0 {
			total = int64(float64(m.size*8) / m.Duration)
		}
		m.VideoRate = max(total-audioTotal, total/2)
	}
	return m, nil
}

func toInt(s string) int64 { v, _ := strconv.ParseInt(s, 10, 64); return v }

// ratio 解析 "30000/1001"、"8:9" 这类分数，无效时返回 0。
func ratio(s, sep string) float64 {
	a, b, ok := strings.Cut(s, sep)
	if !ok {
		return 0
	}
	x, _ := strconv.ParseFloat(a, 64)
	y, _ := strconv.ParseFloat(b, 64)
	if y == 0 {
		return 0
	}
	return x / y
}
