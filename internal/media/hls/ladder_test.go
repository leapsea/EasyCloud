package hls

import (
	"strconv"
	"strings"
	"testing"
)

func TestVariants(t *testing.T) {
	for _, c := range []struct {
		w, h int
		want string
	}{
		{3840, 2160, "640:1138x640 1080:1920x1080 1440:2560x1440"},
		{1920, 1080, "640:1138x640 1080:1920x1080"},
		{1920, 800, "640:1138x474 1080:1920x800"},
		{1280, 720, "640:1138x640 1080:1280x720"},
		{720, 480, "640:720x480"},
		{1080, 1920, "640:640x1138 1080:1080x1920"},
	} {
		var got []string
		for _, v := range variantsFor(c.w, c.h) {
			got = append(got, v.id+":"+strconv.Itoa(v.Width)+"x"+strconv.Itoa(v.Height))
		}
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%dx%d: got %s, want %s", c.w, c.h, s, c.want)
		}
	}
}

func TestOutputRate(t *testing.T) {
	for src, want := range map[float64]frameRate{23.976: {24000, 1001}, 24: {24, 1}, 25: {25, 1}, 50: {25, 1}, 59.94: {30000, 1001}, 120: {30, 1}, 0: {25, 1}} {
		if got := outputRate(src); got != want {
			t.Errorf("%v: got %v, want %v", src, got, want)
		}
	}
}

func TestMasterSizeIsFixed(t *testing.T) {
	m := source{duration: 10, rate: frameRate{24000, 1001}, audio: true, variants: variantsFor(3840, 2160)}
	base := "/dav/" + strings.Repeat("a", 32) + "/.easycloud-hls/" + strings.Repeat("f", 32)
	if n := len(masterPlaylist(base, m)); n != MasterSize {
		t.Fatalf("master is %d bytes, want %d", n, MasterSize)
	}
}

// 字幕轨再多，主列表也保持固定长度，且每个档位都在。
func TestMasterWithManySubtitles(t *testing.T) {
	m := source{duration: 10, rate: frameRate{24000, 1001}, audio: true, variants: variantsFor(3840, 2160)}
	for i := range 100 {
		m.tracks.Subtitles = append(m.tracks.Subtitles, Track{Index: i + 1, Language: "ru", Title: "Russian \"Forced\"\n" + strings.Repeat("字", 100), Text: true})
	}
	body := string(masterPlaylist("/dav/"+strings.Repeat("a", 32)+"/.easycloud-hls/"+strings.Repeat("f", 32), m))
	if len(body) != MasterSize || strings.Count(body, "#EXT-X-STREAM-INF") != 3 || !strings.Contains(body, `SUBTITLES="subs"`) {
		t.Fatalf("bad master (%d bytes):\n%s", len(body), body)
	}
	if strings.Contains(body, `Russian "`) {
		t.Fatal("quotes must be stripped from names")
	}
}

func TestPreferredAudio(t *testing.T) {
	tracks := []Track{{Index: 1, Language: "ru"}, {Index: 2, Language: "en", Title: "Director's Commentary"}, {Index: 3, Language: "en"}}
	got := PreferredFirst(tracks)
	if got[0].Index != 3 || got[1].Index != 1 || got[2].Index != 2 || tracks[0].Index != 1 {
		t.Fatalf("order: %v (input %v)", got, tracks)
	}
	if i := PreferredAudio([]Track{{Language: "ru"}, {Language: "ja"}}); i != 0 {
		t.Fatalf("without English: %d", i)
	}
}
