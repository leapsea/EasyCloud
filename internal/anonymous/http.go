package anonymous

import (
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/easycloud/easycloud/internal/audit"
	"github.com/easycloud/easycloud/internal/filetoken"
	"github.com/easycloud/easycloud/internal/platform/errs"
	"github.com/easycloud/easycloud/internal/platform/httpx"
	"github.com/easycloud/easycloud/internal/settings"
	storageapp "github.com/easycloud/easycloud/internal/storage/app"
	"github.com/easycloud/easycloud/internal/storage/domain"
	"github.com/easycloud/easycloud/internal/thumb"
	"github.com/go-chi/chi/v5"
)

// Prefix is where the public API lives, below /api.
const Prefix = "/anonymous"

const (
	// tokenPurpose is accepted by this package's raw endpoint only: every other
	// endpoint verifies a different purpose and refuses these tokens.
	tokenPurpose = "anonymous-raw"
	tokenTTL     = 30 * time.Minute
)

type HTTP struct {
	subtitles Subtitles // nil: not offered
	svc       *Service
	files     *storageapp.FileService // authorizes with Service.Guard, not with the app's grants
	thumbs    *thumb.Service          // likewise
	signer    *filetoken.Signer
	viewers   func() any
	audit     *audit.Recorder
	log       *slog.Logger
}

// NewHTTP takes files and thumbs that were built with svc.Guard().
func NewHTTP(svc *Service, files *storageapp.FileService, thumbs *thumb.Service, signer *filetoken.Signer, viewers func() any, rec *audit.Recorder, log *slog.Logger) *HTTP {
	return &HTTP{svc: svc, files: files, thumbs: thumbs, signer: signer, viewers: viewers, audit: rec, log: log}
}

// MountPublic registers the visitor API (no session). upload is the tus endpoint.
func (h *HTTP) MountPublic(r chi.Router, upload http.Handler) {
	r.Route(Prefix, func(p chi.Router) {
		p.Use(h.visitor)
		p.Get("/", httpx.Handler(h.meta).With(h.log))
		p.Get("/list", httpx.Handler(h.list).With(h.log))
		p.Get("/download", httpx.Handler(h.download).With(h.log))
		p.Get("/zip", httpx.Handler(h.zip).With(h.log))
		p.Get("/thumb", httpx.Handler(h.thumb).With(h.log))
		p.Get("/tracks", httpx.Handler(h.tracks).With(h.log))
		p.Get("/subtitle", httpx.Handler(h.subtitle).With(h.log))
		p.Post("/token", httpx.Handler(h.token).With(h.log))
		p.Get("/raw/{token}/*", httpx.Handler(h.raw).With(h.log))
		p.Handle("/upload", upload)
		p.Handle("/upload/*", upload)
	})
}

// visitor makes every request act as Visitor, also when the browser happens to
// send a session cookie, and turns everything off together with the drive.
func (h *HTTP) visitor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Robots-Tag", "noindex")
		c, err := h.svc.Config(r.Context())
		if err == nil && !c.Enabled {
			err = ErrOff
		}
		if err != nil {
			httpx.WriteError(w, r, h.log, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(httpx.WithSubject(r.Context(), Visitor)))
	})
}

type uploadInfo struct {
	MaxFileSize   int64 `json:"maxFileSize"` // effective: also bounded by the site-wide limit
	ChunkSize     int64 `json:"chunkSize"`
	TotalSize     int64 `json:"totalSize"`
	UsedBytes     int64 `json:"usedBytes"`
	RetentionDays int64 `json:"retentionDays"`
}

// meta has the shape of a share's metadata, so the same page can show both.
func (h *HTTP) meta(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	c, err := h.svc.Config(ctx)
	if err != nil {
		return err
	}
	if err := h.svc.Ensure(ctx); err != nil {
		return err
	}
	used, _, err := h.svc.Usage(ctx)
	if err != nil {
		return err
	}
	chunk, _, err := h.svc.set.Int(ctx, settings.UploadChunkSize)
	if err != nil {
		return err
	}
	site, _, err := h.svc.set.Int(ctx, settings.UploadMaxFileSize)
	if err != nil {
		return err
	}
	maxFile := c.MaxFileSize
	if site > 0 && (maxFile == 0 || site < maxFile) {
		maxFile = site
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"id": "", "name": "", "owner": "", "isDir": true, "hasPassword": false, "unlocked": true,
		"downloadsLeft": -1, "preview": true, "viewers": h.viewers(),
		"upload": uploadInfo{MaxFileSize: maxFile, ChunkSize: chunk, TotalSize: c.TotalSize, UsedBytes: used, RetentionDays: c.RetentionDays},
	})
	return nil
}

func (h *HTTP) list(w http.ResponseWriter, r *http.Request) error {
	dir, err := h.svc.Path(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		return err
	}
	l, err := h.files.List(r.Context(), Visitor, dir)
	if err != nil {
		return err
	}
	entries := make([]domain.FileEntry, len(l.Entries))
	for i, e := range l.Entries {
		e.Path = h.svc.Rel(r.Context(), e.Path)
		entries[i] = e
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"path": h.svc.Rel(r.Context(), l.Path), "entries": entries})
	return nil
}

func (h *HTTP) record(r *http.Request, action, path, detail string) {
	sub := httpx.Subject(r)
	id := sub.UserID
	if id == visitorID {
		id = "" // not a user
	}
	h.audit.Record(audit.Entry{UserID: id, Username: sub.Username, Action: action, Path: path, Detail: detail, IP: httpx.ClientIP(r)})
}

func (h *HTTP) download(w http.ResponseWriter, r *http.Request) error {
	p, err := h.svc.Path(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		return err
	}
	f, e, err := h.files.Open(r.Context(), Visitor, p)
	if err != nil {
		return err
	}
	defer f.Close()
	disp := "attachment"
	if r.URL.Query().Get("inline") == "1" {
		disp = "inline"
	} else if rg := r.Header.Get("Range"); rg == "" || strings.HasPrefix(rg, "bytes=0-") {
		h.record(r, "anonymous.download", e.Path, "")
	}
	serve(w, r, f, e, disp)
	return nil
}

// Subtitles reads the tracks of an already authorized video (see internal/media/hls).
type Subtitles interface {
	WriteTracks(w http.ResponseWriter, r *http.Request, f *os.File) error
	WriteSubtitle(w http.ResponseWriter, r *http.Request, name string, f *os.File) error
}

// SetSubtitles enables subtitles for previewed videos.
func (h *HTTP) SetSubtitles(s Subtitles) { h.subtitles = s }

func (h *HTTP) video(r *http.Request) (*os.File, string, error) {
	if h.subtitles == nil {
		return nil, "", errs.ErrNotFound
	}
	p, err := h.svc.Path(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		return nil, "", err
	}
	f, e, err := h.files.Open(r.Context(), Visitor, p)
	if err != nil {
		return nil, "", err
	}
	return f, e.Path, nil
}

func (h *HTTP) tracks(w http.ResponseWriter, r *http.Request) error {
	f, _, err := h.video(r)
	if err != nil {
		return err
	}
	defer f.Close()
	return h.subtitles.WriteTracks(w, r, f)
}

func (h *HTTP) subtitle(w http.ResponseWriter, r *http.Request) error {
	f, name, err := h.video(r)
	if err != nil {
		return err
	}
	defer f.Close()
	return h.subtitles.WriteSubtitle(w, r, name, f)
}

// serve sends untrusted content: the CSP sandbox keeps an uploaded HTML or SVG
// file from running scripts on this origin, where signed-in users have sessions.
func serve(w http.ResponseWriter, r *http.Request, f *os.File, e domain.FileEntry, disp string) {
	hd := w.Header()
	hd.Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": e.Name}))
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'")
	ct := e.Mime
	if ct == "" {
		ct = "application/octet-stream"
	}
	hd.Set("Content-Type", ct)
	http.ServeContent(w, r, e.Name, e.ModTime, f)
}

func (h *HTTP) zip(w http.ResponseWriter, r *http.Request) error {
	p, err := h.svc.Path(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		return err
	}
	e, err := h.files.Stat(r.Context(), Visitor, p)
	if err != nil {
		return err
	}
	h.record(r, "anonymous.download", e.Path, "zip")
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": e.Name + ".zip"}))
	if err := h.files.WriteZip(r.Context(), Visitor, []string{p}, w); err != nil {
		h.log.Warn("anonymous zip aborted", "path", p, "err", err)
	}
	return nil
}

func (h *HTTP) thumb(w http.ResponseWriter, r *http.Request) error {
	p, err := h.svc.Path(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		return err
	}
	size, _ := strconv.Atoi(r.URL.Query().Get("size"))
	if size == 0 {
		size = 256
	}
	file, _, err := h.thumbs.Get(r.Context(), Visitor, p, size)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeFile(w, r, file)
	return nil
}

// token issues a URL for one file, for viewer plugins: they run in an opaque
// origin, so they need a cross-origin readable address.
func (h *HTTP) token(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Path string `json:"path"`
	}
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	p, err := h.svc.Path(r.Context(), in.Path)
	if err != nil {
		return err
	}
	e, err := h.files.Stat(r.Context(), Visitor, p)
	if err != nil {
		return err
	}
	if e.IsDir {
		return errs.ErrInvalidInput.WithDetail("not a file")
	}
	tok := h.signer.Issue(filetoken.Claims{UserID: visitorID, Path: e.Path, Purpose: tokenPurpose}, tokenTTL)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"url":       "/api" + Prefix + "/raw/" + tok + "/" + url.PathEscape(e.Name),
		"expiresIn": int(tokenTTL.Seconds()),
	})
	return nil
}

func (h *HTTP) raw(w http.ResponseWriter, r *http.Request) error {
	c, err := h.signer.Verify(chi.URLParam(r, "token"), tokenPurpose)
	if err != nil {
		return errs.ErrNotFound
	}
	f, e, err := h.files.Open(r.Context(), Visitor, c.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	w.Header().Set("Access-Control-Allow-Origin", "*")
	serve(w, r, f, e, "inline")
	return nil
}

type adminResp struct {
	Config
	UsedBytes int64 `json:"usedBytes"`
	Files     int   `json:"files"`
}

// MountAdmin registers the settings (caller applies RequireAdmin).
func (h *HTTP) MountAdmin(r chi.Router) {
	show := func(w http.ResponseWriter, req *http.Request) error {
		c, err := h.svc.Config(req.Context())
		if err != nil {
			return err
		}
		out := adminResp{Config: c}
		if out.UsedBytes, out.Files, err = h.svc.Usage(req.Context()); err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, out)
		return nil
	}
	r.Get(Prefix, httpx.Handler(show).With(h.log))
	// Called right before the file manager opens the directory. Showing the
	// settings must not create it: an administrator who deleted it and comes to
	// switch the drive off would find it back.
	r.Post(Prefix+"/folder", httpx.Handler(func(w http.ResponseWriter, req *http.Request) error {
		c, err := h.svc.Config(req.Context())
		if err != nil {
			return err
		}
		if !c.Enabled {
			return ErrOff
		}
		if err := h.svc.Ensure(req.Context()); err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"path": c.Path})
		return nil
	}).With(h.log))
	r.Put(Prefix, httpx.Handler(func(w http.ResponseWriter, req *http.Request) error {
		var c Config
		if err := httpx.DecodeJSON(req, &c); err != nil {
			return err
		}
		if err := h.svc.Update(req.Context(), httpx.Subject(req).UserID, c); err != nil {
			return err
		}
		h.record(req, "anonymous.update", c.Path,
			fmt.Sprintf("enabled=%t total=%d maxFile=%d days=%d", c.Enabled, c.TotalSize, c.MaxFileSize, c.RetentionDays))
		return show(w, req)
	}).With(h.log))
}
