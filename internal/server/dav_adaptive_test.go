package server_test

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func needFFmpeg(t *testing.T) {
	t.Helper()
	for _, b := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(b); err != nil {
			t.Skip(b + " not installed")
		}
	}
}

func makeVideo(t *testing.T, path, size, rate string, seconds int, extra ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	d := strconv.Itoa(seconds)
	args := []string{"-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=s=" + size + ":r=" + rate + ":d=" + d,
		"-f", "lavfi", "-i", "sine=f=440:d=" + d, "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac"}
	if out, err := exec.Command("ffmpeg", append(append(args, extra...), path)...).CombinedOutput(); err != nil {
		t.Fatalf("make %s: %v %s", path, err, out)
	}
}

var uriRe = regexp.MustCompile(`(?m)^/dav/\S+$`)

// An adaptive endpoint offers every video as a multi-bitrate m3u8 only, is
// read-only, and serves segments without credentials until access is revoked.
func TestWebDAVAdaptive(t *testing.T) {
	needFFmpeg(t)
	e := newEnv(t)
	admin := e.client()
	admin.login("admin", "adminpass1")
	e.write("films/notes.txt", "hello")
	e.write("films/taken.m3u8", "#EXTM3U\n")
	e.write("films/code.ts", "export const a = 1")
	makeVideo(t, filepath.Join(e.data, "films/电影 1.mkv"), "1920x1080", "24000/1001", 21)
	makeVideo(t, filepath.Join(e.data, "films/taken.mp4"), "320x240", "50", 5)
	makeVideo(t, filepath.Join(e.data, "films/twin.mp4"), "320x240", "25", 2)
	makeVideo(t, filepath.Join(e.data, "films/twin.mov"), "320x240", "25", 2)
	e.write("films/broken.mp4", "not a video")
	// A playlist disguised as a video must not make ffmpeg read other files.
	e.write("films/evil.mp4", "#EXTM3U\n#EXTINF:5,\n/etc/hosts\n#EXT-X-ENDLIST\n")

	input := map[string]any{"name": "tv", "slug": "tv", "username": "tv-u", "adaptive": true, "dirs": []map[string]string{
		{"path": "/films", "perm": "rw"}, {"path": "/films/taken.mp4", "alias": "One"}, {"path": "/films/taken.mp4", "folder": "V"},
	}}
	code, body := admin.do("POST", "/api/admin/webdav", input)
	if code != 201 {
		t.Fatalf("create: %d %v", code, body)
	}
	item := body["item"].(map[string]any)
	if item["adaptive"] != true {
		t.Fatalf("adaptive not stored: %v", item)
	}
	d := dav{t, e.ts.URL + "/dav/tv", "tv-u", body["password"].(string)}

	_, list := d.do("PROPFIND", "/films/", "", map[string]string{"Depth": "1"})
	for _, want := range []string{url.PathEscape("电影 1.m3u8"), "/taken.m3u8<", "/taken.mp4.m3u8<", "/twin.mp4.m3u8<", "/twin.mov.m3u8<", "/notes.txt<", "/code.ts<",
		"<D:getcontentlength>2048<", "application/vnd.apple.mpegurl"} {
		if !strings.Contains(list, want) {
			t.Errorf("listing lacks %q", want)
		}
	}
	if regexp.MustCompile(`\.(mkv|mp4|mov)<`).MatchString(list) {
		t.Errorf("originals are listed: %s", list)
	}
	if _, root := d.do("PROPFIND", "/", "", map[string]string{"Depth": "1"}); !strings.Contains(root, "/dav/tv/One.m3u8<") {
		t.Errorf("aliased single file: %s", root)
	}
	if c, _ := d.do("PROPFIND", "/V/taken.m3u8", "", map[string]string{"Depth": "0"}); c != 207 {
		t.Errorf("virtual folder entry: %d", c)
	}

	// Originals are unreachable and nothing can be changed.
	for _, m := range []string{"GET", "HEAD", "PROPFIND", "PUT", "DELETE"} {
		if c, _ := d.do(m, "/films/taken.mp4", "x", nil); c < 400 {
			t.Errorf("%s original: %d", m, c)
		}
	}
	if c, b := d.do("GET", "/films/notes.txt", "", nil); c != 200 || b != "hello" {
		t.Errorf("other files stay readable: %d %q", c, b)
	}
	for _, m := range []string{"PUT", "DELETE", "MKCOL", "LOCK", "PROPPATCH"} {
		d.do(m, "/films/notes.txt", "changed", nil)
		d.do(m, "/films/new", "x", nil)
	}
	d.do("MOVE", "/films/notes.txt", "", map[string]string{"Destination": e.ts.URL + "/dav/tv/films/moved.txt"})
	d.do("COPY", "/films/notes.txt", "", map[string]string{"Destination": e.ts.URL + "/dav/tv/films/copied.txt"})
	if b, _ := os.ReadFile(filepath.Join(e.data, "films/notes.txt")); string(b) != "hello" {
		t.Errorf("file changed: %q", b)
	}
	for _, n := range []string{"new", "moved.txt", "copied.txt"} {
		if _, err := os.Stat(filepath.Join(e.data, "films", n)); err == nil {
			t.Errorf("%s was created", n)
		}
	}
	for _, n := range []string{"broken", "evil"} {
		if c, b := d.do("GET", "/films/"+n+".m3u8", "", nil); c != 415 {
			t.Errorf("%s: %d %s", n, c, b)
		}
	}

	c, master := d.do("GET", "/films/"+url.PathEscape("电影 1.m3u8"), "", nil)
	uris := uriRe.FindAllString(master, -1)
	if c != 200 || len(master) != 2048 || len(uris) != 2 || !strings.Contains(master, "RESOLUTION=1920x1080") {
		t.Fatalf("master: %d %d bytes %s", c, len(master), master)
	}
	if c, part := d.do("GET", "/films/"+url.PathEscape("电影 1.m3u8"), "", map[string]string{"Range": "bytes=0-6"}); c != 206 || part != "#EXTM3U" {
		t.Errorf("range on master: %d %q", c, part)
	}
	// No credentials from here on, like many players.
	c, media, _ := anonGet(t, e.ts.URL+uris[0], nil)
	n := strings.Count(string(media), "#EXTINF")
	if c != 200 || n != 6 || !strings.Contains(string(media), "#EXT-X-ENDLIST") {
		t.Fatalf("media playlist: %d %s", c, media)
	}
	// Segments fetched out of order (seeking) must still line up exactly.
	type stream struct {
		Type   string `json:"codec_type"`
		Pix    string `json:"pix_fmt"`
		Height int    `json:"height"`
		Frames string `json:"nb_read_frames"`
		Start  string `json:"start_time"`
	}
	probe := func(seg []byte) []stream {
		f := filepath.Join(t.TempDir(), "s.ts")
		_ = os.WriteFile(f, seg, 0o600)
		out, err := exec.Command("ffprobe", "-v", "error", "-count_frames", "-show_streams", "-of", "json", f).Output()
		if err != nil {
			t.Fatal(err)
		}
		var p struct{ Streams []stream }
		_ = json.Unmarshal(out, &p)
		return p.Streams
	}
	for _, i := range []int{3, 0, 1, 5, 2} {
		c, seg, hdr := anonGet(t, e.ts.URL+strings.Replace(uris[0], "index.m3u8", strconv.Itoa(i)+".ts", 1), nil)
		if c != 200 || hdr.Get("Content-Type") != "video/mp2t" {
			t.Fatalf("segment %d: %d %s", i, c, seg)
		}
		st := probe(seg)
		if len(st) != 2 {
			t.Fatalf("segment %d streams: %+v", i, st)
		}
		for _, s := range st {
			start, _ := strconv.ParseFloat(s.Start, 64)
			// 96 frames per segment at 23.976 fps, plus a constant offset.
			want := float64(i)*96*1001/24000 + 3.4
			if diff := start - want; diff < -0.1 || diff > 0.1 {
				t.Errorf("segment %d %s starts at %.3f, want ~%.3f", i, s.Type, start, want)
			}
			if s.Type == "video" && (s.Pix != "yuv420p" || s.Height != 640 || (i < 5 && s.Frames != "96")) {
				t.Errorf("segment %d video: %+v", i, s)
			}
		}
	}
	if c, _, _ := anonGet(t, e.ts.URL+strings.Replace(uris[1], "index.m3u8", "2.ts", 1), nil); c != 200 {
		t.Errorf("switching quality: %d", c)
	}
	for _, bad := range []string{"99.ts", "-1.ts", "run.m3u8", "..%2f..%2fx.ts"} {
		if c, _, _ := anonGet(t, e.ts.URL+strings.Replace(uris[0], "index.m3u8", bad, 1), nil); c != 404 {
			t.Errorf("%s: %d", bad, c)
		}
	}

	// Turning the option off restores originals and permissions, and kills old addresses.
	input["adaptive"] = false
	if c, b := admin.do("PUT", "/api/admin/webdav/"+fmt.Sprint(item["id"]), input); c != 200 {
		t.Fatalf("update: %d %v", c, b)
	}
	if c, _, _ := anonGet(t, e.ts.URL+uris[0], nil); c != 404 {
		t.Errorf("address still valid after turning it off: %d", c)
	}
	if c, _ := d.do("GET", "/films/taken.mp4", "", nil); c != 200 {
		t.Errorf("original after turning it off: %d", c)
	}
	if c, _ := d.do("PUT", "/films/new.txt", "x", nil); c != 201 {
		t.Errorf("write after turning it off: %d", c)
	}
}
