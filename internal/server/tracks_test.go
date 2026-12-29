package server_test

import (
	"encoding/json"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// 双音轨（英、俄）加两条文本字幕的 MKV。
func makeMultiTrack(t *testing.T, path string) {
	t.Helper()
	dir := t.TempDir()
	base := filepath.Join(dir, "base.mkv")
	makeVideo(t, base, "640x360", "25", 6)
	args := []string{"-v", "error", "-y", "-i", base}
	for _, line := range []string{"hello", "privet"} {
		srt := filepath.Join(dir, line+".srt")
		if err := os.WriteFile(srt, []byte("1\n00:00:01,000 --> 00:00:02,000\n"+line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		args = append(args, "-i", srt)
	}
	args = append(args, "-map", "0:v", "-map", "0:a", "-map", "0:a", "-map", "1", "-map", "2", "-c", "copy",
		"-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=rus",
		"-metadata:s:s:0", "language=eng", "-metadata:s:s:0", "title=English (SDH)",
		"-metadata:s:s:1", "language=rus", "-metadata:s:s:1", "title=Russian (Forced)", path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
}

func TestTracksAndSubtitles(t *testing.T) {
	needFFmpeg(t)
	e := newEnv(t)
	admin := e.client()
	admin.login("admin", "adminpass1")
	makeMultiTrack(t, filepath.Join(e.data, "v/m.mkv"))
	get := func(p string) (int, string) {
		t.Helper()
		res, err := admin.c.Get(e.ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}

	const tracks = `"audio":[{"index":1,"codec":"aac","language":"en"`
	c, body := get("/api/files/tracks?path=/v/m.mkv")
	if c != 200 || !strings.Contains(body, tracks) || !strings.Contains(body, `"title":"Russian (Forced)"`) {
		t.Fatalf("tracks: %d %s", c, body)
	}
	if c, b := get("/api/files/subtitle?path=/v/m.mkv&track=4"); c != 200 || !strings.HasPrefix(b, "WEBVTT") || !strings.Contains(b, "privet") {
		t.Fatalf("subtitle: %d %q", c, b)
	}
	if c, _ := get("/api/files/subtitle?path=/v/m.mkv&track=1"); c != 404 {
		t.Errorf("audio stream as subtitle: %d", c)
	}
	if c, _, _ := anonGet(t, e.ts.URL+"/api/files/subtitle?path=/v/m.mkv&track=3", nil); c != 401 {
		t.Errorf("anonymous: %d", c)
	}

	// 分享：可预览时提供字幕；限制下载次数的分享不提供。
	share := func(body map[string]any) string {
		t.Helper()
		code, b := admin.do("POST", "/api/shares", body)
		if code != 201 && code != 200 {
			t.Fatalf("share: %d %v", code, b)
		}
		return e.ts.URL + "/api/s/" + b["id"].(string)
	}
	open := share(map[string]any{"path": "/v/m.mkv"})
	if c, b, _ := anonGet(t, open+"/tracks?path=/", nil); c != 200 || !strings.Contains(string(b), tracks) {
		t.Fatalf("share tracks: %d %s", c, b)
	}
	if c, b, _ := anonGet(t, open+"/subtitle?path=/&track=3", nil); c != 200 || !strings.Contains(string(b), "hello") {
		t.Fatalf("share subtitle: %d %s", c, b)
	}
	limited := share(map[string]any{"path": "/v/m.mkv", "maxDownloads": 1})
	if c, _, _ := anonGet(t, limited+"/subtitle?path=/&track=3", nil); c != 403 {
		t.Errorf("limited share: %d", c)
	}

	// 网页实时转码可指定音轨。
	for audio, want := range map[string]int{"2": 200, "0": 400, "x": 400} {
		if c, b := get("/api/files/hls?path=/v/m.mkv&client=a&audio=" + audio); c != want {
			t.Errorf("audio=%s: %d %s", audio, c, b)
		}
	}
	_, master := get("/api/files/hls?path=/v/m.mkv&client=a&audio=2")
	seg := strings.Replace(regexp.MustCompile(`(?m)^/api/files/hls/\S+$`).FindString(master), "index.m3u8", "0.ts", 1)
	c, ts := get(seg)
	if c != 200 {
		t.Fatalf("segment: %d", c)
	}
	f := filepath.Join(t.TempDir(), "0.ts")
	_ = os.WriteFile(f, []byte(ts), 0o600)
	if got := probeFile(t, f).String(); strings.Count(got, "audio:") != 1 {
		t.Errorf("live streams: %s", got)
	}
}

// 转码时只保留选中的音轨，字幕和它们的名称保留。
func TestTranscodeSelectedAudio(t *testing.T) {
	needFFmpeg(t)
	e := newEnv(t)
	admin := e.client()
	admin.login("admin", "adminpass1")
	makeMultiTrack(t, filepath.Join(e.data, "v/m.mkv"))
	task := func(tracks []int) int {
		c, _ := admin.do("POST", "/api/tasks", map[string]any{"kind": "transcode", "sources": []string{"/v/m.mkv"}, "transcode": map[string]any{"audioTracks": tracks}})
		return c
	}
	if c := task([]int{0}); c != 400 {
		t.Fatalf("video stream as audio track: %d", c)
	}
	if c := task([]int{2}); c != 202 {
		t.Fatalf("create: %d", c)
	}
	waitForLong(t, "transcode", func() bool {
		_, b := admin.do("GET", "/api/tasks", nil)
		for _, it := range b["items"].([]any) {
			if it.(map[string]any)["status"] == "done" {
				return true
			}
		}
		return false
	})
	_, got := admin.do("GET", "/api/files/tracks?path=/v/m.mp4", nil)
	b, _ := json.Marshal(got)
	s := string(b)
	audio := got["audio"].([]any)
	if len(audio) != 1 || audio[0].(map[string]any)["language"] != "ru" || audio[0].(map[string]any)["default"] != true {
		t.Errorf("audio: %s", s)
	}
	if !strings.Contains(s, `"title":"English (SDH)"`) || !strings.Contains(s, `"title":"Russian (Forced)"`) {
		t.Errorf("subtitle titles lost: %s", s)
	}
}

// WebDAV 自适应列表：分片带全部音轨，主列表列出字幕。
func TestWebDAVAdaptiveTracks(t *testing.T) {
	needFFmpeg(t)
	e := newEnv(t)
	admin := e.client()
	admin.login("admin", "adminpass1")
	makeMultiTrack(t, filepath.Join(e.data, "films/m.mkv"))
	code, body := admin.do("POST", "/api/admin/webdav", map[string]any{"name": "tv", "slug": "tv", "username": "tv-u", "adaptive": true,
		"dirs": []map[string]string{{"path": "/films", "perm": "r"}}})
	if code != 201 {
		t.Fatalf("create: %d %v", code, body)
	}
	d := dav{t, e.ts.URL + "/dav/tv", "tv-u", body["password"].(string)}
	c, master := d.do("GET", "/films/m.m3u8", "", nil)
	if c != 200 || !strings.Contains(master, `NAME="Russian (Forced)"`) || !strings.Contains(master, `LANGUAGE="ru"`) {
		t.Fatalf("master: %d %s", c, master)
	}
	get := func(p string) (int, []byte) {
		c, b, _ := anonGet(t, e.ts.URL+p, nil)
		return c, b
	}
	sub := regexp.MustCompile(`URI="([^"]+/sub4/index\.m3u8)"`).FindStringSubmatch(master)
	if sub == nil {
		t.Fatalf("no subtitle rendition: %s", master)
	}
	if c, b := get(sub[1]); c != 200 || !strings.Contains(string(b), "s.vtt") {
		t.Fatalf("subtitle playlist: %d %s", c, b)
	}
	if c, b := get(strings.Replace(sub[1], "index.m3u8", "s.vtt", 1)); c != 200 || !strings.Contains(string(b), "X-TIMESTAMP-MAP=MPEGTS:306000") || !strings.Contains(string(b), "privet") {
		t.Fatalf("vtt: %d %s", c, b)
	}
	c, ts := get(strings.Replace(uriRe.FindString(master), "index.m3u8", "0.ts", 1))
	if c != 200 {
		t.Fatalf("segment: %d", c)
	}
	f := filepath.Join(t.TempDir(), "0.ts")
	_ = os.WriteFile(f, ts, 0o600)
	// 字幕映射的起点必须与首个分片里第一帧画面的时间戳一致，否则字幕整体偏移。
	pts, _ := exec.Command("ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "packet=pts_time", "-of", "csv=p=0", f).Output()
	first := math.Inf(1)
	for _, line := range strings.Fields(string(pts)) {
		if v, err := strconv.ParseFloat(strings.Trim(line, ","), 64); err == nil {
			first = min(first, v)
		}
	}
	if math.Abs(first-306000.0/90000) > 0.05 {
		t.Errorf("first video frame at %.3fs, subtitles map to %.3fs", first, 306000.0/90000)
	}
	out, _ := exec.Command("ffprobe", "-v", "error", "-select_streams", "a", "-show_entries", "stream_tags=language", "-of", "csv=p=0", f).Output()
	if s := string(out); !strings.Contains(s, "eng") || !strings.Contains(s, "rus") {
		t.Errorf("segment audio languages: %q", s)
	}
}
