package server

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/core"
)

// File transfer over HTTP: GET /v1/files reads a file by path with range
// requests, PUT /v1/uploads stores one sent from a phone. Both stream, so
// a video does not have to fit in a WebSocket message or in memory.

const (
	// maxUploadsAtOnce bounds uploads in progress across all devices.
	maxUploadsAtOnce = 4
	// uploadTimeout is how long one upload may take.
	uploadTimeout = 30 * time.Minute
	// stagingPrefix names the upload directory of a file sent before its
	// session exists (an attachment on New session).
	stagingPrefix = "new-"
	// maxAttachments bounds the files one session.spawn may attach.
	maxAttachments = 10
)

var uploadExtRe = regexp.MustCompile(`^\.[A-Za-z0-9]{1,10}$`)

// uploadExt is the extension a stored upload keeps: the client's own when
// it is short and plain, otherwise none.
func uploadExt(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	ext := filepath.Ext(name)
	if !uploadExtRe.MatchString(ext) {
		return ""
	}
	return strings.ToLower(ext)
}

// errUploadTooLarge and errUploadEmpty are refusals the client is told.
var (
	errUploadTooLarge = errors.New("file too large")
	errUploadEmpty    = errors.New("empty file")
)

// storeUpload streams body into root/<dir>/ under a safe name and returns
// the absolute path and size. Files older than seven days are pruned first.
func storeUpload(root, dir, name string, body io.Reader, now time.Time) (string, int64, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", 0, err
	}
	if !validSessionDir(dir) {
		return "", 0, errors.New("session has no usable id")
	}
	pruneUploads(root, now.Add(-uploadKeep))
	full := filepath.Join(root, dir)
	if err := os.MkdirAll(full, 0o700); err != nil {
		return "", 0, err
	}
	_ = os.Chmod(root, 0o700)
	_ = os.Chmod(full, 0o700)
	ext := uploadExt(name)
	safe := safeName(name, ext, "file")
	prefix := strconv.FormatInt(now.Unix(), 10) + "-"
	for i := 0; i < 100; i++ {
		fn := prefix + safe
		if i > 0 {
			fn = prefix + strings.TrimSuffix(safe, ext) + "-" + strconv.Itoa(i) + ext
		}
		path := filepath.Join(full, fn)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", 0, err
		}
		n, werr := io.Copy(f, body)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr == nil && n == 0 {
			werr = errUploadEmpty
		}
		if werr != nil {
			_ = os.Remove(path)
			var tooBig *http.MaxBytesError
			if errors.As(werr, &tooBig) {
				werr = errUploadTooLarge
			}
			return "", 0, werr
		}
		return path, n, nil
	}
	return "", 0, errors.New("could not pick a file name")
}

// UploadResult is the reply to PUT /v1/uploads.
type UploadResult struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
}

// uploaded remembers finished uploads by the id their client gave, so one
// retried after a lost answer is not stored twice.
type uploaded struct {
	mu   sync.Mutex
	done map[string]uploadedEntry
}

type uploadedEntry struct {
	res UploadResult
	at  time.Time
}

func newUploaded() *uploaded { return &uploaded{done: map[string]uploadedEntry{}} }

func (u *uploaded) get(device, id string, now time.Time) (UploadResult, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	e, ok := u.done[device+"\x00"+id]
	if !ok || now.Sub(e.at) >= appliedKeep {
		return UploadResult{}, false
	}
	// The file may have been pruned or removed since.
	if _, err := os.Stat(e.res.Path); err != nil {
		return UploadResult{}, false
	}
	return e.res, true
}

func (u *uploaded) put(device, id string, res UploadResult, now time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.done) >= 256 {
		for k, e := range u.done {
			if now.Sub(e.at) >= appliedKeep {
				delete(u.done, k)
			}
		}
		if len(u.done) >= 256 {
			u.done = map[string]uploadedEntry{}
		}
	}
	u.done[device+"\x00"+id] = uploadedEntry{res: res, at: now}
}

// countingWriter counts the body bytes of a response.
type countingWriter struct {
	http.ResponseWriter
	n int64
}

func (c *countingWriter) Write(b []byte) (int, error) {
	n, err := c.ResponseWriter.Write(b)
	c.n += int64(n)
	return n, err
}

// handleFileGet serves GET and HEAD /v1/files?key=<session>&path=<path>.
// A refusal is a 404 with one fixed body, whatever the reason.
func (s *Server) handleFileGet(w http.ResponseWriter, r *http.Request) {
	d := r.Context().Value(deviceKey).(Device)
	key, path := r.URL.Query().Get("key"), r.URL.Query().Get("path")
	var of *openedFile
	sess, ok := s.reg.Get(key)
	if ok {
		var err error
		of, err = s.hub.access().open(sess, path)
		ok = err == nil
	}
	if !ok {
		// The app asks about every path a reply mentions before it offers
		// one, so a refused HEAD is routine; a refused GET is not.
		level := slog.LevelWarn
		if r.Method == http.MethodHead {
			level = slog.LevelDebug
		}
		s.log.Log(r.Context(), level, "file get refused", "session", key, "device", d.ID, "path", path)
		http.Error(w, errFileUnavailable.Error(), http.StatusNotFound)
		return
	}
	defer of.f.Close()
	h := w.Header()
	h.Set("Content-Type", of.mediaType)
	// The file is saved and opened by the app, never rendered against
	// this origin; say so to anything else that fetches it.
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": of.info.Name()}))
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	cw := &countingWriter{ResponseWriter: w}
	http.ServeContent(cw, r, "", of.info.ModTime(), of.f)
	if r.Method != http.MethodHead {
		s.log.Info("file get", "session", key, "device", d.ID, "path", of.real, "bytes", cw.n, "size", of.info.Size(), "range", r.Header.Get("Range"))
	}
}

// uploadCheck is what can be said about an upload before any of it is
// read: that it was already stored under this client id (done), or why it
// will not be taken (code and msg), or neither.
func (s *Server) uploadCheck(d Device, key, cid string, size int64, now time.Time) (done *UploadResult, code int, msg string) {
	if len(cid) > maxClientIDLen {
		return nil, http.StatusBadRequest, "bad request"
	}
	if cid != "" {
		if res, ok := s.hub.uploaded.get(d.ID, cid, now); ok {
			return &res, 0, ""
		}
	}
	if limit := s.cfg.Files.MaxUploadBytes(); size > limit {
		return nil, http.StatusRequestEntityTooLarge, "file larger than " + strconv.FormatInt(limit>>20, 10) + " MB"
	}
	if size == 0 {
		return nil, http.StatusBadRequest, errUploadEmpty.Error()
	}
	if key != "" {
		if _, ok := s.reg.Get(key); !ok {
			return nil, http.StatusNotFound, "unknown session"
		}
	}
	return nil, 0, ""
}

// handleUploadCheck serves GET /v1/uploads/check?size=<bytes>[&key=]
// [&client_id=]. A client asks before it sends, because a refusal of the
// upload itself arrives while the client is still writing the body and is
// lost with the connection. The answer is {} when the upload may go ahead,
// the stored result when this client id was already taken in, and
// otherwise the status and reason the upload would get.
func (s *Server) handleUploadCheck(w http.ResponseWriter, r *http.Request) {
	d := r.Context().Value(deviceKey).(Device)
	q := r.URL.Query()
	size, err := strconv.ParseInt(q.Get("size"), 10, 64)
	if err != nil || size < 0 {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	done, code, msg := s.uploadCheck(d, q.Get("key"), q.Get("client_id"), size, time.Now())
	switch {
	case done != nil:
		writeJSON(w, done)
	case code != 0:
		http.Error(w, msg, code)
	default:
		writeJSON(w, struct{}{})
	}
}

// handleUpload serves PUT /v1/uploads?name=<name>[&key=<session>]
// [&client_id=<id>]: the body is the file. With a session it is stored in
// that session's upload directory; without one, in a staging directory of
// its own, for session.spawn to attach.
func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	d := r.Context().Value(deviceKey).(Device)
	q := r.URL.Query()
	key, name, cid := q.Get("key"), q.Get("name"), q.Get("client_id")
	refuse := func(code int, msg string) {
		s.log.Warn("upload refused", "session", key, "device", d.ID, "err", msg)
		http.Error(w, msg, code)
	}
	if len(name) > 512 {
		refuse(http.StatusBadRequest, "bad request")
		return
	}
	limit := s.cfg.Files.MaxUploadBytes()
	now := time.Now()
	// A length that is not declared is checked as it arrives.
	declared := r.ContentLength
	if declared < 0 {
		declared = 1
	}
	done, code, msg := s.uploadCheck(d, key, cid, declared, now)
	if done != nil {
		// Read what the client is sending before answering, or the answer
		// is lost when the connection closes under it.
		_, _ = io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, limit))
		writeJSON(w, done)
		return
	}
	if code != 0 {
		refuse(code, msg)
		return
	}
	dir := ""
	if key != "" {
		if sess, ok := s.reg.Get(key); ok {
			dir = sess.ID
		}
	}
	// Without a session, or for one whose id cannot name a directory, the
	// file gets a directory of its own.
	if !validSessionDir(dir) {
		var rnd [8]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			refuse(http.StatusInternalServerError, "internal")
			return
		}
		dir = stagingPrefix + hex.EncodeToString(rnd[:])
	}
	select {
	case s.hub.uploadSlots <- struct{}{}:
		defer func() { <-s.hub.uploadSlots }()
	default:
		refuse(http.StatusTooManyRequests, "too many uploads at once")
		return
	}
	_ = http.NewResponseController(w).SetReadDeadline(now.Add(uploadTimeout))
	path, n, err := storeUpload(s.hub.uploadsDir(), dir, name, http.MaxBytesReader(w, r.Body, limit), now)
	switch {
	case errors.Is(err, errUploadTooLarge):
		refuse(http.StatusRequestEntityTooLarge, "file larger than "+strconv.FormatInt(limit>>20, 10)+" MB")
		return
	case errors.Is(err, errUploadEmpty):
		refuse(http.StatusBadRequest, err.Error())
		return
	case err != nil:
		s.log.Warn("upload failed", "session", key, "device", d.ID, "err", err)
		http.Error(w, "upload failed", http.StatusInternalServerError)
		return
	}
	res := UploadResult{Path: path, Bytes: n}
	if cid != "" {
		s.hub.uploaded.put(d.ID, cid, res, now)
	}
	s.log.Info("upload", "session", key, "device", d.ID, "path", path, "bytes", n)
	writeJSON(w, res)
}

// SpawnReq is session.spawn as a client sends it: the session to start,
// and files uploaded beforehand to hand to it.
type SpawnReq struct {
	core.SpawnRequest
	// Attachments are paths PUT /v1/uploads returned.
	Attachments []string `json:"attachments,omitempty"`
}

// withAttachments checks that every attachment is a file in the uploads
// directory and names each at the end of the prompt, the way the composer
// names a file sent to a running session.
func withAttachments(uploadsRoot string, r SpawnReq) (core.SpawnRequest, error) {
	req := r.SpawnRequest
	if len(r.Attachments) == 0 {
		return req, nil
	}
	if len(r.Attachments) > maxAttachments {
		return req, errors.New("too many attachments")
	}
	root := resolvedDir(uploadsRoot)
	var lines []string
	for _, p := range r.Attachments {
		if root == "" || !filepath.IsAbs(p) || len(p) > maxFilePathLen {
			return req, errors.New("attachment not found")
		}
		real, err := filepath.EvalSymlinks(filepath.Clean(p))
		if err != nil || !within(real, root) {
			return req, errors.New("attachment not found")
		}
		if fi, err := os.Lstat(real); err != nil || !fi.Mode().IsRegular() {
			return req, errors.New("attachment not found")
		}
		lines = append(lines, attachedLine(real))
	}
	text := strings.Join(lines, "\n")
	if strings.TrimSpace(req.Prompt) == "" {
		req.Prompt = text
	} else {
		req.Prompt = strings.TrimRight(req.Prompt, "\n") + "\n\n" + text
	}
	return req, nil
}

// attachedLine is how a message names a file stored on the machine.
func attachedLine(path string) string {
	if _, ok := extMediaType[strings.ToLower(filepath.Ext(path))]; ok {
		return "Attached image: " + path
	}
	return "Attached file: " + path
}
