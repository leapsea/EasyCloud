package server_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type probed struct {
	Streams []struct {
		Type   string `json:"codec_type"`
		Codec  string `json:"codec_name"`
		Pix    string `json:"pix_fmt"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
		Rate   string `json:"avg_frame_rate"`
	} `json:"streams"`
}

func probeFile(t *testing.T, path string) (p probed) {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-show_streams", "-of", "json", path).Output()
	if err != nil {
		t.Fatalf("probe %s: %v", path, err)
	}
	_ = json.Unmarshal(out, &p)
	return p
}

func (p probed) String() string {
	var out []string
	for _, s := range p.Streams {
		d := s.Type + ":" + s.Codec
		if s.Type == "video" {
			d += fmt.Sprintf(":%s:%dx%d@%s", s.Pix, s.Width, s.Height, s.Rate)
		}
		out = append(out, d)
	}
	return strings.Join(out, " ")
}

// Background transcoding writes a playable MP4 next to the source: compatible
// streams are copied, everything else is encoded, and nothing is replaced.
func TestTranscodeTask(t *testing.T) {
	needFFmpeg(t)
	e := newEnv(t)
	admin := e.client()
	admin.login("admin", "adminpass1")
	srt := filepath.Join(t.TempDir(), "s.srt")
	_ = os.WriteFile(srt, []byte("1\n00:00:00,000 --> 00:00:01,000\nhi\n"), 0o600)
	h264 := filepath.Join(e.data, "v/copy.mkv")
	makeVideo(t, h264, "640x360", "25", 3)
	makeVideo(t, filepath.Join(e.data, "v/encode.mkv"), "1280x720", "50", 3, "-pix_fmt", "yuv420p10le", "-c:a", "ac3")
	makeVideo(t, filepath.Join(e.data, "v/film.mp4"), "640x360", "25", 1)
	// Two audio tracks and a text subtitle survive.
	if out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-i", h264, "-i", srt, "-map", "0:v", "-map", "0:a", "-map", "0:a", "-map", "1", "-c", "copy", filepath.Join(e.data, "v/film.mkv")).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	e.write("v/bad.mkv", "not a video")
	film, _ := os.ReadFile(filepath.Join(e.data, "v/film.mp4"))

	run := func(src string, opts map[string]any) map[string]any {
		t.Helper()
		c, b := admin.do("POST", "/api/tasks", map[string]any{"kind": "transcode", "sources": []string{src}, "transcode": opts})
		if c != 202 {
			t.Fatalf("create %s: %d %v", src, c, b)
		}
		var task map[string]any
		waitForLong(t, "transcode "+src, func() bool {
			_, b := admin.do("GET", "/api/tasks", nil)
			for _, it := range b["items"].([]any) {
				if m := it.(map[string]any); m["params"].(map[string]any)["sources"].([]any)[0] == src {
					task = m
				}
			}
			return task != nil && task["status"] != "queued" && task["status"] != "running"
		})
		if task["status"] != "done" {
			t.Fatalf("%s: %v", src, task)
		}
		return task
	}
	check := func(task map[string]any, path, want string) {
		t.Helper()
		if got := task["result"].([]any)[0]; got != path {
			t.Fatalf("result %v, want %s", got, path)
		}
		if got := probeFile(t, filepath.Join(e.data, path)).String(); got != want {
			t.Errorf("%s:\n got %s\nwant %s", path, got, want)
		}
		b, _ := os.ReadFile(filepath.Join(e.data, path))
		if m, d := strings.Index(string(b), "moov"), strings.Index(string(b), "mdat"); m < 0 || m > d {
			t.Errorf("%s: index is not at the front", path)
		}
	}

	c, info := admin.do("GET", "/api/files/transcode?path=/v/copy.mkv", nil)
	if c != 200 || info["copyVideo"] != true || info["copyAudio"] != true {
		t.Fatalf("info: %d %v", c, info)
	}
	check(run("/v/copy.mkv", nil), "/v/copy.mp4", "video:h264:yuv420p:640x360@25/1 audio:aac")
	check(run("/v/encode.mkv", map[string]any{"height": 480, "fps": 30, "videoBitrate": 800000, "audioBitrate": 96000}), "/v/encode.mp4", "video:h264:yuv420p:854x480@30/1 audio:aac")
	check(run("/v/film.mkv", map[string]any{"height": 2160}), "/v/film (1).mp4", "video:h264:yuv420p:640x360@25/1 audio:aac audio:aac subtitle:mov_text")
	if b, _ := os.ReadFile(filepath.Join(e.data, "v/film.mp4")); string(b) != string(film) {
		t.Error("the existing film.mp4 was touched")
	}
	if left, _ := filepath.Glob(filepath.Join(e.data, "v/.~easycloud*")); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
	for name, body := range map[string]map[string]any{
		"not a video": {"kind": "transcode", "sources": []string{"/v/bad.mkv"}},
		"bad options": {"kind": "transcode", "sources": []string{"/v/copy.mkv"}, "transcode": map[string]any{"height": 5}},
		"missing":     {"kind": "transcode", "sources": []string{"/v/none.mkv"}},
	} {
		if c, _ := admin.do("POST", "/api/tasks", body); c < 400 || c >= 500 {
			t.Errorf("%s: %d", name, c)
		}
	}
}

// Live playback in the web player needs a signed-in user with access to the file.
func TestLiveTranscode(t *testing.T) {
	needFFmpeg(t)
	e := newEnv(t)
	admin := e.client()
	admin.login("admin", "adminpass1")
	makeVideo(t, filepath.Join(e.data, "v/a.mkv"), "1280x720", "25", 5)
	path := "/api/files/hls?path=" + url.QueryEscape("/v/a.mkv") + "&client=t1"
	get := func(p string) (int, string) {
		res, err := admin.c.Get(e.ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	c, master := get(path)
	uris := regexp.MustCompile(`(?m)^/api/files/hls/\S+$`).FindAllString(master, -1)
	if c != 200 || len(uris) != 2 {
		t.Fatalf("master: %d %s", c, master)
	}
	seg := strings.Replace(uris[0], "index.m3u8", "1.ts", 1)
	if c, b := get(seg); c != 200 || len(b) < 1000 {
		t.Fatalf("segment: %d", c)
	}
	for _, p := range []string{path, uris[0], seg} {
		if c, _, _ := anonGet(t, e.ts.URL+p, nil); c != 401 {
			t.Errorf("anonymous %s: %d", p, c)
		}
	}
	// Opening another video in the same tab ends the previous one at once.
	makeVideo(t, filepath.Join(e.data, "v/b.mkv"), "640x360", "25", 2)
	if c, _ := get("/api/files/hls?path=/v/b.mkv&client=t2"); c != 200 {
		t.Fatalf("other tab: %d", c)
	}
	if c, _ := get(seg); c != 200 {
		t.Errorf("another tab must not interrupt playback: %d", c)
	}
	if c, _ := get("/api/files/hls?path=/v/b.mkv&client=t1"); c != 200 {
		t.Fatalf("next video: %d", c)
	}
	if c, _ := get(seg); c != 404 {
		t.Errorf("previous video still held: %d", c)
	}
	_, master = get(path)
	seg = regexp.MustCompile(`(?m)^/api/files/hls/\S+$`).FindString(master)
	if err := os.Remove(filepath.Join(e.data, "v/a.mkv")); err != nil {
		t.Fatal(err)
	}
	if c, _ := get(seg); c != 404 {
		t.Errorf("after deleting the file: %d", c)
	}
}
