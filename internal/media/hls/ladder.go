package hls

import (
	"fmt"
	"math"
	"path"
	"strings"
)

// rung 是一档清晰度的上限：画面按比例缩放到 W×H 以内（竖屏时宽高互换）。
type rung struct {
	id      string // 出现在地址里的档位名
	w, h    int
	maxrate int    // 视频码率上限，bit/s
	codecs  string // 与编码参数一致的 H.264 High 级别 + AAC-LC
}

// ladder 由低到高排列。主列表按此顺序输出：多数播放器先播第一档再按网速升档，
// CPU 转码下从低档起播最稳。
var ladder = []rung{
	{"640", 1138, 640, 2_000_000, "avc1.64001f,mp4a.40.2"},
	{"1080", 1920, 1080, 6_000_000, "avc1.640028,mp4a.40.2"},
	{"1440", 2560, 1440, 12_000_000, "avc1.640032,mp4a.40.2"},
}

const audioRate = 160_000

// Variant 是某个视频实际提供的一档。
type Variant struct {
	rung
	Width, Height int
}

// variantsFor 选出不超过原片分辨率的档位；原片介于两档之间时，最高一档用原片尺寸。
func variantsFor(w, h int) []Variant {
	var out []Variant
	for _, r := range ladder {
		bw, bh := r.w, r.h
		if h > w {
			bw, bh = bh, bw
		}
		scale := math.Min(float64(bw)/float64(w), float64(bh)/float64(h))
		full := scale >= 1
		if full {
			scale = 1
		}
		v := Variant{rung: r, Width: even(float64(w) * scale), Height: even(float64(h) * scale)}
		if n := len(out); n == 0 || out[n-1].Width != v.Width || out[n-1].Height != v.Height {
			out = append(out, v)
		}
		if full {
			break
		}
	}
	return out
}

// even：yuv420p 要求宽高为偶数。
func even(v float64) int { return max(2, int(math.Round(v/2))*2) }

// frameRate 是精确的分数帧率。
type frameRate struct{ num, den int }

func (f frameRate) value() float64 { return float64(f.num) / float64(f.den) }

var rates = []frameRate{{15, 1}, {24000, 1001}, {24, 1}, {25, 1}, {30000, 1001}, {30, 1}}

// outputRate 归一到最接近的标准帧率；高于 30 的减半（50→25，59.94→29.97），减轻 CPU 负担。
func outputRate(src float64) frameRate {
	for src > 31 {
		src /= 2
	}
	best := rates[2]
	for _, r := range rates {
		if math.Abs(r.value()-src) < math.Abs(best.value()-src) {
			best = r
		}
	}
	if src <= 0 {
		return frameRate{25, 1}
	}
	return best
}

const segmentTarget = 4 // 每片约 4 秒

// framesPerSegment：每片帧数固定，因此从任意一片重新开始转码，分片边界都完全一致。
func (f frameRate) framesPerSegment() int { return int(math.Round(f.value() * segmentTarget)) }

func (f frameRate) segmentSeconds() float64 {
	return float64(f.framesPerSegment()*f.den) / float64(f.num)
}

// videoExt 是会被替换成 m3u8 的视频格式。
var videoExt = map[string]bool{
	".mp4": true, ".m4v": true, ".mov": true, ".mkv": true, ".webm": true, ".avi": true, ".ts": true, ".m2ts": true, ".mts": true,
	".mpg": true, ".mpeg": true, ".vob": true, ".wmv": true, ".asf": true, ".flv": true, ".f4v": true, ".3gp": true, ".ogv": true,
	".rm": true, ".rmvb": true,
}

// IsVideo 判断文件是否按视频处理。很小的 .ts 视为源代码（TypeScript）而不是视频流。
func IsVideo(name string, size int64) bool {
	ext := strings.ToLower(path.Ext(name))
	return videoExt[ext] && (ext != ".ts" || size > 256<<10)
}

// MasterSize 是主列表的固定字节数：WebDAV 列目录时必须给出准确大小，
// 而那时不可能逐个分析视频，所以内容统一用空行补齐到这个长度。
const MasterSize = 8192 // 预留字幕轨列表的空间

// const MasterSize = 2048 // 只有视频档位时的长度

func masterPlaylist(base string, m source) []byte {
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-INDEPENDENT-SEGMENTS\n")
	subs := subtitleMedia(&b, base, m)
	// 分片里每多一条音轨就多一份音频码率。
	extraAudio := max(0, len(m.tracks.Audio)-1) * audioRate
	for _, v := range m.variants {
		codecs := v.codecs
		if !m.audio {
			codecs, _, _ = strings.Cut(codecs, ",")
		}
		peak := (v.maxrate + audioRate + extraAudio) * 11 / 10 // 含 TS 封装开销
		fmt.Fprintf(&b, "#EXT-X-STREAM-INF:BANDWIDTH=%d,RESOLUTION=%dx%d,FRAME-RATE=%.3f,CODECS=\"%s\"%s\n%s/%s/index.m3u8\n",
			peak, v.Width, v.Height, m.rate.value(), codecs, subs, base, v.id)
	}
	if pad := MasterSize - b.Len(); pad > 0 {
		b.WriteString(strings.Repeat("\n", pad))
	}
	return []byte(b.String())
}

// segments 返回分片数和最后一片的时长。
func (m source) segments() (n int, last float64) {
	d := m.rate.segmentSeconds()
	n = max(1, int(math.Ceil((m.duration-0.1)/d)))
	return n, math.Max(0.1, m.duration-float64(n-1)*d)
}

// mediaPlaylist 一次给出全部分片，播放器因此能显示总时长并任意拖动；分片在被请求时才转码。
func mediaPlaylist(m source) []byte {
	n, last := m.segments()
	d := m.rate.segmentSeconds()
	var b strings.Builder
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-INDEPENDENT-SEGMENTS\n", int(math.Ceil(d)))
	for i := range n {
		dur := d
		if i == n-1 {
			dur = last
		}
		fmt.Fprintf(&b, "#EXTINF:%.6f,\n%d.ts\n", dur, i)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return []byte(b.String())
}

const (
	variantReserve = 1536 // 为各档位的行预留的字节数
	maxTrackName   = 60
)

// subtitleMedia 写入字幕轨声明，返回每个档位行需要追加的属性。放不下固定长度的轨道被略去。
func subtitleMedia(b *strings.Builder, base string, m source) string {
	names := map[string]int{}
	attr := ""
	for n, t := range m.tracks.Subtitles {
		name := t.Title
		if name == "" {
			name = t.Language
		}
		if name == "" {
			name = fmt.Sprintf("Subtitle %d", n+1)
		}
		// 属性值里不允许引号和换行。
		name = strings.Map(func(r rune) rune {
			if r == '"' || r < ' ' {
				return -1
			}
			return r
		}, name)
		if r := []rune(name); len(r) > maxTrackName {
			name = string(r[:maxTrackName])
		}
		if names[name]++; names[name] > 1 { // 同组内名称必须唯一
			name = fmt.Sprintf("%s (%d)", name, names[name])
		}
		line := fmt.Sprintf("#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID=\"subs\",NAME=\"%s\",DEFAULT=NO,AUTOSELECT=NO", name)
		if t.Language != "" && !strings.ContainsAny(t.Language, "\"\r\n") {
			line += fmt.Sprintf(",LANGUAGE=\"%s\"", t.Language)
		}
		line += fmt.Sprintf(",URI=\"%s/sub%d/index.m3u8\"\n", base, t.Index)
		if b.Len()+len(line) > MasterSize-variantReserve {
			break
		}
		b.WriteString(line)
		attr = ",SUBTITLES=\"subs\""
	}
	return attr
}

// subtitlePlaylist 把整片字幕作为唯一分片。
func subtitlePlaylist(m source) []byte {
	return []byte(fmt.Sprintf("#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXTINF:%.6f,\ns.vtt\n#EXT-X-ENDLIST\n",
		int(math.Ceil(m.duration)), m.duration))
}
