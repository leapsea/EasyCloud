package server_test

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (c *client) anonCreate(dir, name string, size int, extra string) (int, string) {
	c.e.t.Helper()
	enc := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	req, _ := http.NewRequest("POST", c.e.ts.URL+"/api/anonymous/upload/", nil)
	req.Header.Set("Tus-Resumable", "1.0.0")
	req.Header.Set("Upload-Length", fmt.Sprint(size))
	req.Header.Set("Upload-Metadata", "filename "+enc(name)+",dir "+enc(dir)+extra)
	res, err := c.c.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode, res.Header.Get("Location")
}

func TestAnonymousDrive(t *testing.T) {
	e := newEnv(t)
	admin, v := e.client(), e.client() // v never signs in
	admin.login("admin", "adminpass1")
	e.write("user/admin/secret.txt", "TOP SECRET")
	e.write("top.txt", "TOP SECRET")

	// Off by default, and only administrators configure it.
	for _, p := range []string{"/", "/list", "/download?path=/a", "/zip", "/thumb?path=/a", "/raw/x/y"} {
		if c, b := v.do("GET", "/api/anonymous"+p, nil); c != 404 || b["code"] != "ANONYMOUS_OFF" {
			t.Fatalf("off %s: %d %v", p, c, b)
		}
	}
	if c, _ := v.anonCreate("/", "a.txt", 1, ""); c != 404 {
		t.Fatalf("upload while off: %d", c)
	}
	cfg := map[string]any{"enabled": true, "path": "/anonymous", "totalSize": 100, "maxFileSize": 60, "retentionDays": 7}
	if c, _ := v.do("PUT", "/api/admin/anonymous", cfg); c != 401 {
		t.Fatalf("visitor configures: %d", c)
	}
	if c, b := admin.do("PUT", "/api/admin/anonymous", map[string]any{"enabled": true, "path": "/anonymous", "totalSize": 0}); c != 400 {
		t.Fatalf("no total size: %d %v", c, b)
	}
	if c, b := admin.do("PUT", "/api/admin/anonymous", cfg); c != 200 || b["enabled"] != true {
		t.Fatalf("enable: %d %v", c, b)
	}

	// Upload; a second file of the same name is numbered even if overwrite is asked for.
	put := func(name, content, extra string) string {
		t.Helper()
		c, loc := v.anonCreate("/", name, len(content), extra)
		if c != 201 || !strings.Contains(loc, "/api/anonymous/upload/") {
			t.Fatalf("create %s: %d %s", name, c, loc)
		}
		c, p := v.tusPatch(loc, []byte(content))
		if c != 204 {
			t.Fatalf("patch %s: %d", name, c)
		}
		p, _ = url.PathUnescape(p)
		return p
	}
	if p := put("a.html", "<script>1</script>", ""); p != "/a.html" {
		t.Fatalf("path %q", p)
	}
	if p := put("a.html", "second", ",onConflict "+base64.StdEncoding.EncodeToString([]byte("overwrite"))); p == "/a.html" {
		t.Fatal("overwrote another visitor's file")
	}
	if b, _ := os.ReadFile(filepath.Join(e.data, "anonymous", "a.html")); string(b) != "<script>1</script>" {
		t.Fatalf("stored %q", b)
	}

	// Everybody may browse and download; uploaded HTML is sandboxed.
	if c, b := v.do("GET", "/api/anonymous/list?path=/", nil); c != 200 || len(names(b)) != 2 {
		t.Fatalf("list: %d %v", c, b)
	}
	c, b, h := anonGet(t, e.ts.URL+"/api/anonymous/download?path=/a.html&inline=1", nil)
	if c != 200 || string(b) != "<script>1</script>" || !strings.HasPrefix(h.Get("Content-Security-Policy"), "sandbox;") {
		t.Fatalf("download: %d %q %v", c, b, h)
	}
	for _, p := range []string{"/../top.txt", "/../user/admin/secret.txt", "/%2e%2e/top.txt", "/.easycloud"} {
		for _, ep := range []string{"download", "list", "zip", "thumb"} {
			if c, b, _ := anonGet(t, e.ts.URL+"/api/anonymous/"+ep+"?path="+p, nil); c < 400 {
				t.Fatalf("%s %s: %d %q", ep, p, c, b)
			}
		}
	}
	if c, _ := v.anonCreate("/../user/admin", "x.txt", 1, ""); c < 400 {
		t.Fatalf("upload outside: %d", c)
	}

	// The preview token opens one file here, and nothing on any other endpoint.
	_, tk := v.do("POST", "/api/anonymous/token", map[string]string{"path": "/a.html"})
	u := tk["url"].(string)
	if c, _, _ := anonGet(t, e.ts.URL+u, nil); c != 200 {
		t.Fatalf("raw: %d", c)
	}
	tok := strings.Split(strings.TrimPrefix(u, "/api/anonymous/raw/"), "/")[0]
	if c, _, _ := anonGet(t, e.ts.URL+"/api/raw/"+tok+"/a.html", nil); c != 404 {
		t.Fatalf("anonymous token accepted by /api/raw: %d", c)
	}
	_, ut := admin.do("POST", "/api/files/token", map[string]string{"path": "/top.txt"})
	utok := strings.Split(strings.TrimPrefix(ut["url"].(string), "/api/raw/"), "/")[0]
	if c, _, _ := anonGet(t, e.ts.URL+"/api/anonymous/raw/"+utok+"/top.txt", nil); c != 404 {
		t.Fatalf("app token accepted by the anonymous drive: %d", c)
	}
	// Existing endpoints still demand a login, with or without the token.
	for _, p := range []string{"/api/files/list?path=/anonymous", "/api/files/download?path=/anonymous/a.html", "/api/admin/anonymous", "/api/auth/me"} {
		req, _ := http.NewRequest("GET", e.ts.URL+p, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.AddCookie(&http.Cookie{Name: "ec_session", Value: tok})
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatalf("%s without a session: %d", p, res.StatusCode)
		}
	}

	// Limits: 24 bytes are used. Unfinished uploads hold their declared size.
	if c, _ := v.anonCreate("/", "big", 61, ""); c != 413 {
		t.Fatalf("over the file limit: %d", c)
	}
	c, loc := v.anonCreate("/", "one", 50, "")
	if c != 201 {
		t.Fatalf("first: %d", c)
	}
	if c, _ := v.anonCreate("/", "two", 50, ""); c != 507 {
		t.Fatalf("over the total: %d", c)
	}
	req, _ := http.NewRequest("DELETE", loc, nil)
	req.Header.Set("Tus-Resumable", "1.0.0")
	if res, err := v.c.Do(req); err != nil || res.StatusCode != 204 {
		t.Fatalf("cancel: %v %v", res, err)
	}
	// Parallel requests cannot share the freed space.
	ok := make(chan int, 8)
	for i := range 8 {
		go func() { c, _ := e.client().anonCreate("/", fmt.Sprint("p", i), 50, ""); ok <- c }()
	}
	n := 0
	for range 8 {
		if <-ok == 201 {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d parallel uploads of 50 bytes admitted into 76 free", n)
	}

	// An upload cannot be continued through the signed-in endpoint or vice versa.
	_, own := admin.tusCreate("/", "admin.bin", 3)
	id := own[strings.LastIndex(own, "/")+1:]
	if c, _ := v.tusPatch(e.ts.URL+"/api/anonymous/upload/"+id, []byte("abc")); c != 404 {
		t.Fatalf("visitor continued a user's upload: %d", c)
	}

	// Renaming the folder in the file manager keeps the drive working.
	if c, b := admin.do("POST", "/api/files/rename", map[string]string{"path": "/anonymous", "name": "pub"}); c != 200 {
		t.Fatalf("rename: %d %v", c, b)
	}
	if _, b := admin.do("GET", "/api/admin/anonymous", nil); b["path"] != "/pub" {
		t.Fatalf("location after the rename: %v", b["path"])
	}
	if c, b := v.do("GET", "/api/anonymous/list?path=/", nil); c != 200 || len(names(b)) != 2 {
		t.Fatalf("list after the rename: %d %v", c, b)
	}
	_, tk = v.do("POST", "/api/anonymous/token", map[string]string{"path": "/a.html"})
	u, cfg["path"] = tk["url"].(string), "/pub"

	// Off again: files stay, access ends at once.
	cfg["enabled"] = false
	admin.do("PUT", "/api/admin/anonymous", cfg)
	if c, _, _ := anonGet(t, e.ts.URL+u, nil); c != 404 {
		t.Fatalf("token still works after switching off: %d", c)
	}
	if _, err := os.Stat(filepath.Join(e.data, "pub", "a.html")); err != nil {
		t.Fatal(err)
	}
}

// The folder is created when the drive is switched on or opened, never by
// looking at the settings or switching off.
func TestAnonymousFolderCreation(t *testing.T) {
	e := newEnv(t)
	admin := e.client()
	admin.login("admin", "adminpass1")
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(e.data, name))
		return err == nil
	}
	cfg := map[string]any{"enabled": false, "path": "/anonymous", "totalSize": 100, "maxFileSize": 0, "retentionDays": 7}
	set := func(on bool, p string) {
		t.Helper()
		cfg["enabled"], cfg["path"] = on, p
		if c, b := admin.do("PUT", "/api/admin/anonymous", cfg); c != 200 {
			t.Fatalf("enabled=%v path=%s: %d %v", on, p, c, b)
		}
	}
	const folder = "/api/admin/anonymous/folder"

	// Off: neither the settings, nor opening, nor choosing a location creates one.
	admin.do("GET", "/api/admin/anonymous", nil)
	if c, b := admin.do("POST", folder, nil); c != 404 || b["code"] != "ANONYMOUS_OFF" {
		t.Fatalf("open while off: %d %v", c, b)
	}
	set(false, "/other")
	set(false, "/anonymous")
	if exists("anonymous") || exists("other") {
		t.Fatal("folder created while off")
	}

	set(true, "/anonymous")
	if !exists("anonymous") {
		t.Fatal("no folder after switching on")
	}

	// Deleted while on: opening it from the settings brings it back.
	remove := func() {
		t.Helper()
		if err := os.Remove(filepath.Join(e.data, "anonymous")); err != nil {
			t.Fatal(err)
		}
	}
	remove()
	if c, _ := e.client().do("POST", folder, nil); c != 401 {
		t.Fatalf("visitor opens the folder: %d", c)
	}
	if c, b := admin.do("POST", folder, nil); c != 200 || b["path"] != "/anonymous" || !exists("anonymous") {
		t.Fatalf("open: %d %v", c, b)
	}

	// Deleted, then switched off from the settings page: it stays deleted.
	remove()
	admin.do("GET", "/api/admin/anonymous", nil)
	set(false, "/anonymous")
	admin.do("GET", "/api/admin/anonymous", nil)
	if exists("anonymous") {
		t.Fatal("folder came back by switching off")
	}
}
