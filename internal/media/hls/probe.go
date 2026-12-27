package hls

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
)

// source 是转码需要的原片信息。
type source struct {
	duration   float64
	rate       frameRate
	audio      bool
	hdr        bool
	interlaced bool
	variants   []Variant
	tracks     Tracks // 仅 Source.Rich 时填充
}

// formats 限定 ffmpeg 能打开的容器。播放列表类格式（hls、concat 等）会引用其他文件，
// 伪装成视频的播放列表绝不能借转码读到授权范围之外的内容。
const formats = "matroska,webm,mov,mp4,avi,mpegts,mpeg,mpegvideo,asf,flv,live_flv,ogg,rm"

const probeTimeout = 20 * time.Second

var errNoVideo = errors.New("no playable video stream")

// InputArgs 是读取用户文件时必须带上的 ffmpeg/ffprobe 参数。
func InputArgs() []string {
	return []string{"-format_whitelist", formats, "-protocol_whitelist", "file"}
}

// probe 通过 /dev/fd/3 分析已打开的文件，路径不会离开受限的目录句柄。
func probe(ctx context.Context, bin string, f *os.File) (source, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	args := append([]string{"-v", "error"}, InputArgs()...)
	cmd := exec.CommandContext(ctx, bin, append(args, "-print_format", "json", "-show_format", "-show_streams", "/dev/fd/3")...)
	cmd.ExtraFiles = []*os.File{f}
	out, err := cmd.Output()
	if err != nil {
		return source{}, fmt.Errorf("ffprobe: %w", err)
	}
	var p struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType     string `json:"codec_type"`
			Width         int    `json:"width"`
			Height        int    `json:"height"`
			SAR           string `json:"sample_aspect_ratio"`
			AvgFrameRate  string `json:"avg_frame_rate"`
			RFrameRate    string `json:"r_frame_rate"`
			ColorTransfer string `json:"color_transfer"`
			FieldOrder    string `json:"field_order"`
			Disposition   struct {
				AttachedPic int `json:"attached_pic"`
			} `json:"disposition"`
			SideData []struct {
				Rotation float64 `json:"rotation"`
			} `json:"side_data_list"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &p); err != nil {
		return source{}, fmt.Errorf("ffprobe: %w", err)
	}
	var m source
	m.duration, _ = strconv.ParseFloat(p.Format.Duration, 64)
	for _, st := range p.Streams {
		switch {
		case st.CodecType == "audio":
			m.audio = true
		case st.CodecType == "video" && st.Disposition.AttachedPic == 0 && len(m.variants) == 0 && st.Width > 0 && st.Height > 0:
			fps := ratio(st.AvgFrameRate, "/")
			if fps == 0 {
				fps = ratio(st.RFrameRate, "/")
			}
			m.rate = outputRate(fps)
			m.hdr = st.ColorTransfer == "smpte2084" || st.ColorTransfer == "arib-std-b67"
			m.interlaced = st.FieldOrder != "" && st.FieldOrder != "progressive" && st.FieldOrder != "unknown"
			w, h := float64(st.Width), float64(st.Height)
			if sar := ratio(st.SAR, ":"); sar > 0 { // 非方形像素（DVD 等）按显示宽度计算
				w *= sar
			}
			for _, sd := range st.SideData { // ffmpeg 会自动转正手机竖拍的视频
				if int(math.Abs(sd.Rotation))%180 == 90 {
					w, h = h, w
				}
			}
			m.variants = variantsFor(int(math.Round(w)), int(math.Round(h)))
		}
	}
	if len(m.variants) == 0 || m.duration <= 0 {
		return source{}, errNoVideo
	}
	return m, nil
}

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
