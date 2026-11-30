package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/core"
)

// fileTypes are the files a paired device may open by path, by extension,
// with the media type each is served as. Anything else is refused: a file
// without an extension, a key, a database, a dotfile.
var fileTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".webp": "image/webp",
	".gif":  "image/gif",
	".heic": "image/heic",

	".mp4":  "video/mp4",
	".mov":  "video/quicktime",
	".m4v":  "video/x-m4v",
	".webm": "video/webm",

	".mp3":  "audio/mpeg",
	".m4a":  "audio/mp4",
	".wav":  "audio/wav",
	".ogg":  "audio/ogg",
	".aac":  "audio/aac",
	".flac": "audio/flac",

	".pdf": "application/pdf",

	".md":   "text/markdown; charset=utf-8",
	".txt":  "text/plain; charset=utf-8",
	".log":  "text/plain; charset=utf-8",
	".csv":  "text/csv; charset=utf-8",
	".tsv":  "text/tab-separated-values; charset=utf-8",
	".json": "application/json",
	".html": "text/html; charset=utf-8",
	".htm":  "text/html; charset=utf-8",
}

// textExts are the served types that are read as text. A text file is the
// kind that holds a token or a setting, so one below a hidden folder is not
// served even inside a session's own folder (a project's .claude or .vscode
// settings, for instance), where a picture or a video is.
var textExts = map[string]bool{".md": true, ".txt": true, ".log": true, ".csv": true, ".tsv": true, ".json": true, ".html": true, ".htm": true}

// maxFilePathLen bounds a path a client may ask for.
const maxFilePathLen = 4096

// errFileUnavailable is the one error for a path that is not served,
// whatever the reason, so a client cannot probe which files exist.
var errFileUnavailable = errors.New("file not available")

// fileAccess says which files a paired device may read by path.
type fileAccess struct {
	// uploads is where files sent from phones are stored.
	uploads string
	// roots are the configured directories, as written.
	roots []string
}

// openedFile is a file that passed fileAccess.open. The caller closes f.
type openedFile struct {
	f         *os.File
	info      os.FileInfo
	mediaType string
	// real is the path with symbolic links resolved.
	real string
}

// isImage reports whether the file is one the chat shows inline.
func (o *openedFile) isImage() bool {
	_, ok := extMediaType[strings.ToLower(filepath.Ext(o.real))]
	return ok
}

// hasHidden reports whether a relative path has an element that starts
// with a dot.
func hasHidden(rel string) bool {
	for _, p := range strings.Split(rel, string(filepath.Separator)) {
		if strings.HasPrefix(p, ".") {
			return true
		}
	}
	return false
}

// allowed reports whether the file at real (links resolved) may be served
// to someone looking at session s, and whether it must also belong to the
// daemon's user. A file is served from:
//
//   - the uploads directory;
//   - the session's scratchpad;
//   - the session's working directory, unless that directory is the home
//     directory or above it, where it would admit everything a root does
//     and the dot directories as well. Below a hidden folder of it, media
//     only: text is false for a picture, video, audio file or PDF;
//   - a configured root, when no element of the path below the root starts
//     with a dot (so nothing under ~/.ssh, ~/.config or an agent's own
//     home). Below a root that is not inside the home directory, such as
//     the shared /tmp, only files owned by the daemon's user.
func (a fileAccess) allowed(s core.Session, real, home string, text bool) (needOwner, ok bool) {
	if d := resolvedDir(a.uploads); d != "" && within(real, d) {
		return false, true
	}
	if inScratchpad(real, s.ID) {
		return false, true
	}
	homeReal := resolvedDir(home)
	if d := resolvedDir(s.Cwd); d != "" && within(real, d) && !(homeReal != "" && (homeReal == d || within(homeReal, d))) {
		if rel, err := filepath.Rel(d, real); err == nil && !(text && hasHidden(rel)) {
			return false, true
		}
	}
	for _, r := range a.roots {
		d := resolvedDir(config.Expand(r))
		if d == "" || !within(real, d) {
			continue
		}
		rel, err := filepath.Rel(d, real)
		if err != nil || hasHidden(rel) {
			continue
		}
		inHome := homeReal != "" && (d == homeReal || within(d, homeReal))
		return !inHome, true
	}
	return false, false
}

// open resolves a path a client asked for and opens the file when the
// session may show it. "~/" is the home directory and a relative path is
// taken from the session's working directory, as the agent wrote it.
// Every refusal is errFileUnavailable.
func (a fileAccess) open(s core.Session, path string) (*openedFile, error) {
	if path == "" || len(path) > maxFilePathLen || strings.ContainsRune(path, 0) {
		return nil, errFileUnavailable
	}
	home, _ := os.UserHomeDir()
	if strings.HasPrefix(path, "~/") && home != "" {
		path = filepath.Join(home, path[2:])
	}
	if !filepath.IsAbs(path) {
		if s.Cwd == "" || !filepath.IsAbs(s.Cwd) {
			return nil, errFileUnavailable
		}
		path = filepath.Join(s.Cwd, path)
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(path))
	if err != nil {
		return nil, errFileUnavailable
	}
	name := filepath.Base(real)
	ext := strings.ToLower(filepath.Ext(name))
	mt, ok := fileTypes[ext]
	if !ok || strings.HasPrefix(name, ".") {
		return nil, errFileUnavailable
	}
	needOwner, ok := a.allowed(s, real, home, textExts[ext])
	if !ok {
		return nil, errFileUnavailable
	}
	f, err := openResolved(real)
	if err != nil {
		return nil, errFileUnavailable
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return nil, errFileUnavailable
	}
	if needOwner {
		if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
			f.Close()
			return nil, errFileUnavailable
		}
	}
	return &openedFile{f: f, info: fi, mediaType: mt, real: real}, nil
}
