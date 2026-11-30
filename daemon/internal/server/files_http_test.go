package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/core"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
)

// httpEnv is the daemon's HTTP handler with one paired device and one
// session of a fake provider, started in a repository under a home
// directory of its own.
type httpEnv struct {
	t       *testing.T
	srv     *Server
	h       http.Handler
	token   string
	key     string
	home    string
	repo    string
	uploads string
	calls   string // the tmux recorder's log
}

func newHTTPEnv(t *testing.T, tune func(*config.Config)) *httpEnv {
	t.Helper()
	real := func(d string) string {
		r, err := filepath.EvalSymlinks(d)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	home := real(t.TempDir())
	t.Setenv("HOME", home)
	dir := t.TempDir()
	bin, calls := filepath.Join(dir, "tmux"), filepath.Join(dir, "calls.log")
	script := "#!/bin/sh\n" +
		"for a in \"$@\"; do printf '%s\\037' \"$a\" >> '" + calls + "'; done\n" +
		"printf '\\n' >> '" + calls + "'\n" +
		"case \"$1\" in new-session) echo '%1';; esac\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(home, "work", "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Tmux.Binary = bin
	cfg.Workspaces = []string{filepath.Join(home, "work")}
	cfg.Cswap.Binary = filepath.Join(dir, "no-cswap")
	if tune != nil {
		tune(cfg)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	f := &providertest.Fake{ID: "fake", Home: t.TempDir()}
	reg := core.NewWith(cfg, log, []provider.Provider{f})
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := store.NewPairingCode("test")
	if err != nil {
		t.Fatal(err)
	}
	_, tok, err := store.Pair("127.0.0.1", code, "phone", "")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(cfg, reg, store, log, false)
	srv.hub.uploads = real(t.TempDir())
	ph, err := reg.Spawn(context.Background(), core.SpawnRequest{Provider: "fake", Dir: repo})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(calls)
	return &httpEnv{t: t, srv: srv, h: srv.routes(), token: tok, key: ph.Key, home: home, repo: repo, uploads: srv.hub.uploads, calls: calls}
}

func (e *httpEnv) do(method, target string, body io.Reader, hdr map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, target, body)
	req.RemoteAddr = "127.0.0.1:50000"
	req.Header.Set("Authorization", "Bearer "+e.token)
	for k, v := range hdr {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func (e *httpEnv) get(path string, hdr map[string]string) *httptest.ResponseRecorder {
	return e.do("GET", "/v1/files?key="+url.QueryEscape(e.key)+"&path="+url.QueryEscape(path), nil, hdr)
}

func (e *httpEnv) put(query string, body []byte) (*httptest.ResponseRecorder, UploadResult) {
	e.t.Helper()
	rec := e.do("PUT", "/v1/uploads?"+query, bytes.NewReader(body), nil)
	var res UploadResult
	if rec.Code == 200 {
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			e.t.Fatalf("reply is not JSON: %q", rec.Body.String())
		}
	}
	return rec, res
}

func TestFilesRoute(t *testing.T) {
	e := newHTTPEnv(t, nil)
	content := []byte("0123456789abcdef")
	clip := filepath.Join(e.home, "Videos", "clip.mp4")
	_ = os.MkdirAll(filepath.Dir(clip), 0o700)
	if err := os.WriteFile(clip, content, 0o600); err != nil {
		t.Fatal(err)
	}
	secret := write(t, filepath.Join(e.home, ".config", "app", "settings.json"))

	rec := e.get(clip, nil)
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), content) {
		t.Fatalf("get: %d %q", rec.Code, rec.Body.String())
	}
	h := rec.Header()
	if h.Get("Content-Type") != "video/mp4" || h.Get("Accept-Ranges") != "bytes" || !strings.Contains(h.Get("Content-Disposition"), "attachment") ||
		!strings.Contains(h.Get("Content-Disposition"), "clip.mp4") || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "no-store" {
		t.Fatalf("headers = %v", h)
	}
	// A range, as a resumed download asks for.
	rec = e.get(clip, map[string]string{"Range": "bytes=10-"})
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "abcdef" || rec.Header().Get("Content-Range") != "bytes 10-15/16" {
		t.Fatalf("range: %d %q %q", rec.Code, rec.Body.String(), rec.Header().Get("Content-Range"))
	}
	// HEAD gives the size and type without the body.
	rec = e.do("HEAD", "/v1/files?key="+url.QueryEscape(e.key)+"&path="+url.QueryEscape("~/Videos/clip.mp4"), nil, nil)
	if rec.Code != 200 || rec.Header().Get("Content-Length") != "16" || rec.Body.Len() != 0 {
		t.Fatalf("head: %d %v %q", rec.Code, rec.Header(), rec.Body.String())
	}

	// Every refusal looks the same.
	refused := e.get(secret, nil)
	if refused.Code != http.StatusNotFound {
		t.Fatalf("~/.config: %d", refused.Code)
	}
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"a missing file":     e.get(filepath.Join(e.home, "Videos", "nope.mp4"), nil),
		"no path":            e.get("", nil),
		"an unknown session": e.do("GET", "/v1/files?key=fake:nope&path="+url.QueryEscape(clip), nil, nil),
	} {
		if rec.Code != refused.Code || rec.Body.String() != refused.Body.String() {
			t.Errorf("%s: %d %q, want %d %q", name, rec.Code, rec.Body.String(), refused.Code, refused.Body.String())
		}
	}

	// Not without the device's token, and not from a public address.
	if rec := e.get(clip, map[string]string{"Authorization": ""}); rec.Code != http.StatusUnauthorized || rec.Body.Len() != 0 {
		t.Fatalf("no token: %d %q", rec.Code, rec.Body.String())
	}
	if rec := e.get(clip, map[string]string{"Authorization": "Bearer nope"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token: %d", rec.Code)
	}
	req := httptest.NewRequest("GET", "/v1/files?key="+url.QueryEscape(e.key)+"&path="+url.QueryEscape(clip), nil)
	req.RemoteAddr = "8.8.8.8:4000"
	req.Header.Set("Authorization", "Bearer "+e.token)
	pub := httptest.NewRecorder()
	e.h.ServeHTTP(pub, req)
	if pub.Code != http.StatusForbidden {
		t.Fatalf("public source: %d", pub.Code)
	}
}

// With no roots configured, only the session's own places are served.
func TestFilesRouteWithoutRoots(t *testing.T) {
	e := newHTTPEnv(t, func(c *config.Config) { c.Files.Roots = []string{} })
	clip := write(t, filepath.Join(e.home, "Videos", "clip.mp4"))
	inRepo := write(t, filepath.Join(e.repo, "notes.md"))
	if rec := e.get(clip, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("outside the session folder: %d", rec.Code)
	}
	if rec := e.get(inRepo, nil); rec.Code != 200 || rec.Header().Get("Content-Type") != "text/markdown; charset=utf-8" {
		t.Fatalf("in the session folder: %d %v", rec.Code, rec.Header())
	}
	if rec := e.get("notes.md", nil); rec.Code != 200 {
		t.Fatalf("relative: %d", rec.Code)
	}
}

func TestUploadRoute(t *testing.T) {
	e := newHTTPEnv(t, nil)
	body := []byte("%PDF-1.7 pretend")

	// For a session: stored in its upload directory, private, under a
	// safe name that keeps the extension.
	rec, res := e.put("key="+url.QueryEscape(e.key)+"&name="+url.QueryEscape("../../My Brief (final).PDF"), body)
	if rec.Code != 200 || res.Bytes != int64(len(body)) {
		t.Fatalf("put: %d %q", rec.Code, rec.Body.String())
	}
	if dir := filepath.Dir(res.Path); dir != filepath.Join(e.uploads, "pending") {
		t.Fatalf("stored in %s", dir)
	}
	if name := filepath.Base(res.Path); !strings.HasSuffix(name, "-MyBrieffinal.pdf") {
		t.Fatalf("stored as %s", name)
	}
	fi, err := os.Stat(res.Path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("stored file: %v %v", fi, err)
	}
	if got, _ := os.ReadFile(res.Path); !bytes.Equal(got, body) {
		t.Fatalf("stored content = %q", got)
	}
	// It can be read back by path.
	if rec := e.get(res.Path, nil); rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), body) || rec.Header().Get("Content-Type") != "application/pdf" {
		t.Fatalf("read back: %d", rec.Code)
	}

	// Without a session: a staging directory of its own.
	rec, staged := e.put("name=clip.mov", body)
	if rec.Code != 200 || !strings.HasPrefix(filepath.Base(filepath.Dir(staged.Path)), stagingPrefix) || filepath.Dir(filepath.Dir(staged.Path)) != e.uploads {
		t.Fatalf("staged: %d %+v", rec.Code, staged)
	}
	// Any type is taken; an extension that is not short and plain is dropped.
	for name, suffix := range map[string]string{"": "-file", "notes": "-notes", "a.tar.gz": "-a.tar.gz", "x.sh;rm -rf": "-x", "evil.p/../../h": "-h", "run.EXE": "-run.exe", "y." + strings.Repeat("z", 12): "-y"} {
		rec, res := e.put("name="+url.QueryEscape(name), body)
		if rec.Code != 200 || !strings.HasSuffix(res.Path, suffix) || !within(res.Path, e.uploads) {
			t.Errorf("name %q: %d stored as %q, want suffix %q", name, rec.Code, res.Path, suffix)
		}
	}

	// A retry with the same id gets the first answer and stores nothing new.
	_, first := e.put("name=a.txt&client_id=abc123", body)
	before, _ := filepath.Glob(filepath.Join(e.uploads, "*", "*"))
	rec, again := e.put("name=a.txt&client_id=abc123", body)
	after, _ := filepath.Glob(filepath.Join(e.uploads, "*", "*"))
	if rec.Code != 200 || again != first || len(after) != len(before) {
		t.Fatalf("retry: %d %+v vs %+v, %d files then %d", rec.Code, again, first, len(before), len(after))
	}
	// Another device's same id is its own upload.
	other := e.srv.hub.uploaded
	if _, ok := other.get("another-device", "abc123", fi.ModTime()); ok {
		t.Fatal("an upload id is shared across devices")
	}

	for name, c := range map[string]struct {
		query string
		body  []byte
		code  int
	}{
		"empty":              {"name=a.txt", nil, http.StatusBadRequest},
		"an unknown session": {"key=fake:nope&name=a.txt", body, http.StatusNotFound},
		"a long client id":   {"name=a.txt&client_id=" + strings.Repeat("x", maxClientIDLen+1), body, http.StatusBadRequest},
	} {
		before, _ := filepath.Glob(filepath.Join(e.uploads, "*", "*"))
		rec, _ := e.put(c.query, c.body)
		after, _ := filepath.Glob(filepath.Join(e.uploads, "*", "*"))
		if rec.Code != c.code || len(after) != len(before) {
			t.Errorf("%s: %d (want %d), %d files then %d", name, rec.Code, c.code, len(before), len(after))
		}
	}
	if rec := e.do("PUT", "/v1/uploads?name=a.txt", bytes.NewReader(body), map[string]string{"Authorization": ""}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", rec.Code)
	}
}

// Before sending, a client asks; the answer is what the upload would get.
func TestUploadCheck(t *testing.T) {
	e := newHTTPEnv(t, func(c *config.Config) { c.Files.MaxUploadMB = 1 })
	check := func(query string) (int, string) {
		rec := e.do("GET", "/v1/uploads/check?"+query, nil, nil)
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}
	k := url.QueryEscape(e.key)
	for name, c := range map[string]struct {
		query string
		code  int
		body  string
	}{
		"may go ahead":       {"size=1000&key=" + k, 200, "{}"},
		"without a session":  {"size=1000", 200, "{}"},
		"at the limit":       {"size=1048576", 200, "{}"},
		"too large":          {"size=1048577&key=" + k, http.StatusRequestEntityTooLarge, "file larger than 1 MB"},
		"empty":              {"size=0", http.StatusBadRequest, "empty file"},
		"an unknown session": {"size=10&key=fake:nope", http.StatusNotFound, "unknown session"},
		"no size":            {"key=" + k, http.StatusBadRequest, "bad request"},
		"a negative size":    {"size=-5", http.StatusBadRequest, "bad request"},
		"a long client id":   {"size=10&client_id=" + strings.Repeat("x", maxClientIDLen+1), http.StatusBadRequest, "bad request"},
	} {
		if code, body := check(c.query); code != c.code || body != c.body {
			t.Errorf("%s: %d %q, want %d %q", name, code, body, c.code, c.body)
		}
	}
	// One already stored under this id is answered with where it is, and
	// the upload itself, sent again, is read to the end and answered the same.
	_, first := e.put("name=a.txt&client_id=abc&key="+k, []byte("hello"))
	code, body := check("size=5&client_id=abc&key=" + k)
	var res UploadResult
	if err := json.Unmarshal([]byte(body), &res); code != 200 || err != nil || res != first {
		t.Fatalf("already stored: %d %q", code, body)
	}
	rec := e.do("PUT", "/v1/uploads?name=a.txt&client_id=abc&key="+k, bytes.NewReader([]byte("hello")), nil)
	if rec.Code != 200 {
		t.Fatalf("resent: %d", rec.Code)
	}
	if rec := e.do("GET", "/v1/uploads/check?size=10", nil, map[string]string{"Authorization": ""}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", rec.Code)
	}
	if ms, _ := filepath.Glob(filepath.Join(e.uploads, "*", "*")); len(ms) != 1 {
		t.Fatalf("%d files stored", len(ms))
	}
}

func TestUploadLimit(t *testing.T) {
	e := newHTTPEnv(t, func(c *config.Config) { c.Files.MaxUploadMB = 1 })
	big := make([]byte, 1<<20+1)
	count := func() int {
		ms, _ := filepath.Glob(filepath.Join(e.uploads, "*", "*"))
		return len(ms)
	}
	// Refused on the declared length, before anything is written.
	if rec, _ := e.put("name=big.mp4", big); rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "1 MB") || count() != 0 {
		t.Fatalf("declared: %d %q, %d files", rec.Code, rec.Body.String(), count())
	}
	// And when the length is not declared, once the limit is passed; the
	// partial file is removed.
	req := httptest.NewRequest("PUT", "/v1/uploads?name=big.mp4", io.NopCloser(bytes.NewReader(big)))
	req.ContentLength = -1
	req.RemoteAddr = "127.0.0.1:50000"
	req.Header.Set("Authorization", "Bearer "+e.token)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge || count() != 0 {
		t.Fatalf("streamed: %d, %d files", rec.Code, count())
	}
	if rec, _ := e.put("name=ok.mp4", big[:1<<20]); rec.Code != 200 || count() != 1 {
		t.Fatalf("at the limit: %d, %d files", rec.Code, count())
	}

	// No more than a few at once.
	for i := 0; i < maxUploadsAtOnce; i++ {
		e.srv.hub.uploadSlots <- struct{}{}
	}
	if rec, _ := e.put("name=a.txt", []byte("x")); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("all slots busy: %d", rec.Code)
	}
}

// Files uploaded before the session exists are named in its first prompt.
func TestSpawnWithAttachments(t *testing.T) {
	e := newHTTPEnv(t, nil)
	_, pdf := e.put("name=brief.pdf", []byte("pdf"))
	_, png := e.put("name=shot.png", pngBytes)
	spawn := func(req map[string]any) *httptest.ResponseRecorder {
		req["provider"], req["dir"] = "fake", e.repo
		b, _ := json.Marshal(req)
		return e.do("POST", "/v1/sessions/spawn", bytes.NewReader(b), nil)
	}
	prompt := func() string {
		t.Helper()
		b, err := os.ReadFile(e.calls)
		if err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(e.calls)
		// One record per call: every argument ends in \x1f, the record in
		// a newline. A prompt has newlines of its own.
		for _, rec := range strings.Split(string(b), "\x1f\n") {
			args := strings.Split(rec, "\x1f")
			for i, a := range args {
				if a == "--" && args[0] == "new-session" {
					return strings.Join(args[i+1:], "\x1f")
				}
			}
		}
		return ""
	}
	if rec := spawn(map[string]any{"prompt": "Review these\n", "attachments": []string{pdf.Path, png.Path}}); rec.Code != 200 {
		t.Fatalf("spawn: %d %q", rec.Code, rec.Body.String())
	}
	if got, want := prompt(), "Review these\n\nAttached file: "+pdf.Path+"\nAttached image: "+png.Path; !strings.HasSuffix(got, want) {
		t.Fatalf("prompt = %q, want it to end %q", got, want)
	}
	// With no prompt, the files are the prompt.
	if rec := spawn(map[string]any{"attachments": []string{pdf.Path}}); rec.Code != 200 {
		t.Fatalf("spawn: %d", rec.Code)
	}
	if got, want := prompt(), "Attached file: "+pdf.Path; !strings.HasSuffix(got, want) {
		t.Fatalf("prompt = %q", got)
	}

	// Only files in the uploads directory can be attached.
	outside := write(t, filepath.Join(e.repo, "notes.md"))
	link := filepath.Join(filepath.Dir(pdf.Path), "link.md")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	many := make([]string, maxAttachments+1)
	for i := range many {
		many[i] = pdf.Path
	}
	for name, list := range map[string][]string{
		"a file elsewhere":        {outside},
		"a link out of uploads":   {link},
		"a relative path":         {"brief.pdf"},
		"a directory":             {filepath.Dir(pdf.Path)},
		"a missing file":          {filepath.Join(e.uploads, "new-x", "gone.pdf")},
		"dot-dot out of uploads":  {filepath.Join(e.uploads, "..", filepath.Base(e.repo), "notes.md")},
		"too many":                many,
		"one good, one elsewhere": {pdf.Path, outside},
	} {
		rec := spawn(map[string]any{"prompt": "x", "attachments": list})
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, rec.Code)
		}
		if _, err := os.Stat(e.calls); err == nil {
			t.Errorf("%s: a session was started: %q", name, prompt())
		}
	}
}

// The same over the WebSocket call the app uses.
func TestSpawnWithAttachmentsOverTheSocket(t *testing.T) {
	e := newHTTPEnv(t, nil)
	_, pdf := e.put("name=brief.pdf", []byte("pdf"))
	if got, err := withAttachments(e.uploads, SpawnReq{SpawnRequest: core.SpawnRequest{Provider: "fake", Prompt: "hi"}, Attachments: []string{pdf.Path}}); err != nil || got.Prompt != "hi\n\nAttached file: "+pdf.Path {
		t.Fatalf("prompt = %q, %v", got.Prompt, err)
	}
	var sr SpawnReq
	if err := json.Unmarshal([]byte(`{"provider":"fake","dir":"/x","model":"m","effort":"high","attachments":["/a"]}`), &sr); err != nil || sr.Provider != "fake" || sr.Model != "m" || sr.Effort != "high" || len(sr.Attachments) != 1 {
		t.Fatalf("decoded = %+v, %v", sr, err)
	}
}
