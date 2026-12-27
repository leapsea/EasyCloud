package hls

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Track 是一条音轨或字幕轨。
type Track struct {
	Index    int    `json:"index"` // ffmpeg 的流序号
	Codec    string `json:"codec"`
	Language string `json:"language,omitempty"` // BCP 47；原片未注明时为空
	Title    string `json:"title,omitempty"`
	Channels int    `json:"channels,omitempty"`
	Default  bool   `json:"default,omitempty"`
	Forced   bool   `json:"forced,omitempty"`
	Text     bool   `json:"text,omitempty"` // 字幕能否转换为文本（图形字幕不能）
}

// Tracks 是一个视频里可供选择的轨道。
type Tracks struct {
	Audio     []Track `json:"audio"`
	Subtitles []Track `json:"subtitles"`
}

// Disposition 对应 ffprobe 的 disposition 字段。
type Disposition struct {
	Default     int `json:"default"`
	Forced      int `json:"forced"`
	AttachedPic int `json:"attached_pic"`
}

// textCodecs 是可以转换为 WebVTT 或 MP4 文本字幕的编码；PGS、VobSub 是图片，转换不了。
var textCodecs = map[string]bool{"subrip": true, "ass": true, "ssa": true, "webvtt": true, "mov_text": true, "text": true}

// MKV 用 ISO 639-2 三字母代码，浏览器与 HLS 播放器按两字母代码匹配语言。
var languages = map[string]string{
	"ara": "ar", "bul": "bg", "cat": "ca", "ces": "cs", "cze": "cs", "chi": "zh", "zho": "zh", "dan": "da", "deu": "de", "ger": "de",
	"ell": "el", "gre": "el", "eng": "en", "est": "et", "fin": "fi", "fra": "fr", "fre": "fr", "heb": "he", "hin": "hi", "hrv": "hr",
	"hun": "hu", "ice": "is", "isl": "is", "ind": "id", "ita": "it", "jpn": "ja", "kor": "ko", "lav": "lv", "lit": "lt", "may": "ms",
	"msa": "ms", "dut": "nl", "nld": "nl", "nor": "no", "nob": "nb", "pol": "pl", "por": "pt", "ron": "ro", "rum": "ro", "rus": "ru",
	"slk": "sk", "slo": "sk", "slv": "sl", "spa": "es", "srp": "sr", "swe": "sv", "tam": "ta", "tel": "te", "tha": "th", "tur": "tr",
	"ukr": "uk", "vie": "vi",
}

// NewTrack 从 ffprobe 的一条流信息整理出轨道描述。
func NewTrack(index int, codec string, channels int, tags map[string]string, d Disposition) Track {
	lang := strings.ToLower(tags["language"])
	if lang == "und" {
		lang = ""
	}
	if two := languages[lang]; two != "" {
		lang = two
	}
	title := tags["title"]
	if h := tags["handler_name"]; title == "" && h != "" && !strings.HasSuffix(h, "Handler") {
		title = h // MP4 没有 title 标签，名称记录在这里
	}
	return Track{Index: index, Codec: codec, Channels: channels, Language: lang, Title: title,
		Default: d.Default == 1, Forced: d.Forced == 1, Text: textCodecs[codec]}
}

// probeTracks 列出音轨和字幕轨。
func probeTracks(ctx context.Context, bin string, f *os.File) (Tracks, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	// 非 Linux 系统上子进程与这里共享读写位置。
	if _, err := f.Seek(0, 0); err != nil {
		return Tracks{}, err
	}
	args := append([]string{"-v", "error"}, InputArgs()...)
	cmd := exec.CommandContext(ctx, bin, append(args, "-print_format", "json", "-show_streams", "/dev/fd/3")...)
	cmd.ExtraFiles = []*os.File{f}
	out, err := cmd.Output()
	if err != nil {
		return Tracks{}, fmt.Errorf("ffprobe: %w", err)
	}
	var p struct {
		Streams []struct {
			Index       int               `json:"index"`
			Type        string            `json:"codec_type"`
			Codec       string            `json:"codec_name"`
			Channels    int               `json:"channels"`
			Tags        map[string]string `json:"tags"`
			Disposition Disposition       `json:"disposition"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &p); err != nil {
		return Tracks{}, fmt.Errorf("ffprobe: %w", err)
	}
	t := Tracks{Audio: []Track{}, Subtitles: []Track{}}
	for _, st := range p.Streams {
		switch {
		case st.Type == "audio" && st.Channels > 0:
			t.Audio = append(t.Audio, NewTrack(st.Index, st.Codec, st.Channels, st.Tags, st.Disposition))
		case st.Type == "subtitle":
			t.Subtitles = append(t.Subtitles, NewTrack(st.Index, st.Codec, 0, st.Tags, st.Disposition))
		}
	}
	return t, nil
}

// PreferredAudio 返回默认音轨在 tracks 里的下标：第一条英语正片音轨，没有英语时取第一条。
func PreferredAudio(tracks []Track) int {
	for i, t := range tracks {
		lang, _, _ := strings.Cut(strings.ReplaceAll(t.Language, "_", "-"), "-")
		if lang == "en" && !strings.Contains(strings.ToLower(t.Title), "commentary") {
			return i
		}
	}
	return 0
}

// PreferredFirst 把默认音轨排到最前，其余保持原顺序。
func PreferredFirst(tracks []Track) []Track {
	if len(tracks) == 0 {
		return tracks
	}
	i := PreferredAudio(tracks)
	out := append([]Track{tracks[i]}, tracks[:i]...)
	return append(out, tracks[i+1:]...)
}
