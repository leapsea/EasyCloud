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
