package server

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/core"
)

// write creates a file with its directories and returns its path.
func write(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("content of "+filepath.Base(path)), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// accessEnv is a home directory with a project, a shared directory outside
// it and an uploads directory.
type accessEnv struct {
	home, proj, shared, uploads string
	a                           fileAccess
	s                           core.Session
}

func newAccessEnv(t *testing.T) *accessEnv {
	t.Helper()
	// Resolved, as a session's working directory is: on macOS the
	// temporary directory is itself behind a link.
	dir := func() string {
		d, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	e := &accessEnv{home: dir(), shared: dir(), uploads: dir()}
	t.Setenv("HOME", e.home)
	e.proj = filepath.Join(e.home, "proj")
	if err := os.MkdirAll(e.proj, 0o700); err != nil {
		t.Fatal(err)
	}
	e.a = fileAccess{uploads: e.uploads, roots: []string{"~", e.shared}}
	e.s = core.Session{Key: "claude:s1", ID: "s1", Cwd: e.proj}
	return e
}

func (e *accessEnv) served(t *testing.T, a fileAccess, s core.Session, path string) bool {
	t.Helper()
	of, err := a.open(s, path)
	if err != nil {
		if err != errFileUnavailable {
			t.Fatalf("%s: refusal is %v, want the one refusal", path, err)
		}
		return false
	}
	of.f.Close()
	return true
}

func TestFileAccess(t *testing.T) {
	e := newAccessEnv(t)
	clip := write(t, filepath.Join(e.home, "Videos", "launch", "clip.mp4"))
	inProj := write(t, filepath.Join(e.proj, "out", "report.pdf"))
	hiddenInProj := write(t, filepath.Join(e.proj, ".playwright-mcp", "shot.png"))
	projSettings := write(t, filepath.Join(e.proj, ".claude", "settings.local.json"))
	projHiddenNotes := write(t, filepath.Join(e.proj, "docs", ".drafts", "notes.md"))
	dotConfig := write(t, filepath.Join(e.home, ".config", "app", "settings.json"))
	agentHome := write(t, filepath.Join(e.home, ".claude", "creds.json"))
	dotFile := write(t, filepath.Join(e.home, "Videos", ".draft.mp4"))
	dotDirDeep := write(t, filepath.Join(e.home, "Videos", ".cache", "x.mp4"))
	noExt := write(t, filepath.Join(e.home, "notes"))
	key := write(t, filepath.Join(e.home, "keys", "id.pem"))
	env := write(t, filepath.Join(e.proj, "prod.env"))
	dotEnv := write(t, filepath.Join(e.proj, ".env"))
	shared := write(t, filepath.Join(e.shared, "render", "final.mov"))
	sharedHidden := write(t, filepath.Join(e.shared, ".x", "final.mov"))
	upload := write(t, filepath.Join(e.uploads, "new-0a1b", "1-brief.pdf"))
	elsewhere := write(t, filepath.Join(t.TempDir(), "other.mp4"))

	for _, c := range []struct {
		name, path string
		want       bool
	}{
		{"a video under the home directory", clip, true},
		{"the same, home-relative", "~/Videos/launch/clip.mp4", true},
		{"a file in the session folder", inProj, true},
		{"the same, relative to the session folder", "out/report.pdf", true},
		{"relative, climbing out into the home directory", "../Videos/launch/clip.mp4", true},
		{"a picture in a hidden folder inside the session folder", hiddenInProj, true},
		{"settings in a hidden folder inside the session folder", projSettings, false},
		{"the same, relative", ".claude/settings.local.json", false},
		{"text in a hidden folder further down the session folder", projHiddenNotes, false},
		{"a root outside the home directory", shared, true},
		{"an upload of another session", upload, true},
		{"~/.config", dotConfig, false},
		{"an agent's own home", agentHome, false},
		{"home-relative into a hidden folder", "~/.config/app/settings.json", false},
		{"relative into a hidden folder", "../.config/app/settings.json", false},
		{"a hidden file", dotFile, false},
		{"a hidden folder further down", dotDirDeep, false},
		{"a hidden folder under another root", sharedHidden, false},
		{"no extension", noExt, false},
		{"a key", key, false},
		{"an env file", env, false},
		{".env in the session folder", dotEnv, false},
		{"outside every root", elsewhere, false},
		{"a directory", filepath.Join(e.home, "Videos"), false},
		{"a missing file", filepath.Join(e.home, "Videos", "nope.mp4"), false},
		{"empty", "", false},
		{"a NUL", clip + "\x00.png", false},
		{"too long", "/" + strings.Repeat("a", maxFilePathLen) + ".png", false},
	} {
		if got := e.served(t, e.a, e.s, c.path); got != c.want {
			t.Errorf("%s (%s): served = %v, want %v", c.name, c.path, got, c.want)
		}
	}

	of, err := e.a.open(e.s, clip)
	if err != nil {
		t.Fatal(err)
	}
	defer of.f.Close()
	if of.mediaType != "video/mp4" || of.real != clip || of.info.Size() == 0 || of.isImage() {
		t.Fatalf("opened = %+v", of)
	}
}

// A session whose folder is the home directory, or above it, gets no more
// than the roots give: its folder would otherwise open every dot directory.
func TestFileAccessSessionInHome(t *testing.T) {
	e := newAccessEnv(t)
	clip := write(t, filepath.Join(e.home, "Videos", "clip.mp4"))
	dotConfig := write(t, filepath.Join(e.home, ".config", "app", "settings.json"))
	for _, cwd := range []string{e.home, filepath.Dir(e.home)} {
		s := core.Session{ID: "s1", Cwd: cwd}
		if !e.served(t, e.a, s, clip) {
			t.Errorf("cwd %s: a plain file under home refused", cwd)
		}
		if e.served(t, e.a, s, dotConfig) {
			t.Errorf("cwd %s: ~/.config served", cwd)
		}
		// With no roots, such a session reads nothing by path.
		if e.served(t, fileAccess{uploads: e.uploads}, s, clip) {
			t.Errorf("cwd %s: served without a root", cwd)
		}
	}
}

func TestFileAccessWithoutRoots(t *testing.T) {
	e := newAccessEnv(t)
	a := fileAccess{uploads: e.uploads}
	clip := write(t, filepath.Join(e.home, "Videos", "clip.mp4"))
	inProj := write(t, filepath.Join(e.proj, "notes.md"))
	if e.served(t, a, e.s, clip) {
		t.Error("a file outside the session folder served with no roots")
	}
	if !e.served(t, a, e.s, inProj) {
		t.Error("a file in the session folder refused")
	}
	// The file system root is never a root.
	if e.served(t, fileAccess{uploads: e.uploads, roots: []string{"/"}}, core.Session{ID: "s1", Cwd: "/"}, filepath.Join(t.TempDir(), "x.png")) {
		t.Error("the file system root admitted a file")
	}
}

// A link is followed first and the file it leads to is what is judged.
func TestFileAccessLinks(t *testing.T) {
	e := newAccessEnv(t)
	secret := write(t, filepath.Join(e.home, ".claude", "creds.json"))
	clip := write(t, filepath.Join(e.home, "Videos", "clip.mp4"))
	outside := write(t, filepath.Join(t.TempDir(), "x.mp4"))
	link := func(target, at string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	if e.served(t, e.a, e.s, link(secret, filepath.Join(e.proj, "innocent.json"))) {
		t.Error("a link in the session folder into ~/.claude served")
	}
	if e.served(t, e.a, e.s, link(filepath.Join(e.home, ".claude"), filepath.Join(e.home, "Videos", "dir"))+"/creds.json") {
		t.Error("a linked directory into ~/.claude served")
	}
	if e.served(t, e.a, e.s, link(outside, filepath.Join(e.home, "Videos", "out.mp4"))) {
		t.Error("a link out of every root served")
	}
	if !e.served(t, e.a, e.s, link(clip, filepath.Join(e.proj, "clip.mp4"))) {
		t.Error("a link to a file that may be served refused")
	}
}

// Something that is not a regular file is refused without waiting on it.
func TestFileAccessNotAFile(t *testing.T) {
	e := newAccessEnv(t)
	fifo := filepath.Join(e.proj, "pipe.mp4")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("no fifo here:", err)
	}
	if e.served(t, e.a, e.s, fifo) {
		t.Error("a fifo served")
	}
}

// Below a root outside the home directory only the daemon's own files are
// served: /tmp is shared with every user of the machine.
func TestFileAccessOwner(t *testing.T) {
	e := newAccessEnv(t)
	mine := write(t, filepath.Join(e.shared, "mine.png"))
	if need, ok := e.a.allowed(e.s, mine, e.home, false); !ok || !need {
		t.Fatalf("shared root: needOwner=%v ok=%v", need, ok)
	}
	if need, ok := e.a.allowed(e.s, write(t, filepath.Join(e.home, "pic.png")), e.home, false); !ok || need {
		t.Fatalf("home root: needOwner=%v ok=%v", need, ok)
	}
	if os.Getuid() == 0 {
		t.Skip("running as root: every file is the daemon's own")
	}
	// A file of another user that this user can read, wherever one is.
	var theirs string
	for _, pat := range []string{"/usr/share/pixmaps/*.png", "/usr/share/doc/*/*.txt", "/usr/share/doc/*/*.md", "/usr/share/icons/*/*/*/*.png", "/System/Library/CoreServices/*.png"} {
		ms, _ := filepath.Glob(pat)
		for _, m := range ms {
			fi, err := os.Stat(m)
			st, _ := fi.Sys().(*syscall.Stat_t)
			if real, rerr := filepath.EvalSymlinks(m); err == nil && rerr == nil && real == m && fi.Mode().IsRegular() && st != nil && int(st.Uid) != os.Getuid() {
				theirs = m
				break
			}
		}
		if theirs != "" {
			break
		}
	}
	if theirs == "" {
		t.Skip("no file of another user to try")
	}
	a := fileAccess{uploads: e.uploads, roots: []string{filepath.Dir(theirs)}}
	if e.served(t, a, e.s, theirs) {
		t.Errorf("%s, a file of another user under a root outside home, served", theirs)
	}
}
