package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/ledger"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

var _ provider.UsageScanner = Provider{}

// UsageFiles lists every session file under a projects directory that
// changed since a time: the sessions' own, and those of their subagents,
// which Claude Code keeps in folders beside them.
func (Provider) UsageFiles(store string, since time.Time) []provider.UsageFile {
	var out []provider.UsageFile
	_ = filepath.WalkDir(store, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		// A session file is a plain file. A link, a pipe or a device with
		// that name is never opened: one can hold the reader for good.
		fi, err := d.Info()
		if err != nil || !fi.Mode().IsRegular() || fi.ModTime().Before(since) {
			return nil
		}
		out = append(out, provider.UsageFile{Path: path, Size: fi.Size(), ModTime: fi.ModTime()})
		return nil
	})
	return out
}

// How much of a file one ScanUsage call reads, and the longest line it
// takes in. A line beyond that (a pasted image) is no reply with a usage
// record worth its size, and is passed over.
const (
	usageScanBytes = 32 << 20
	usageLineMax   = 8 << 20
)

// What a usage record may say and still be counted. The files are written
// by the CLI, but anything that can write to the home can write one: a
// count that is no count, a name of any length or a day that has not come
// would stay in the ledger and on every phone.
const (
	usageTokensMax = 1 << 40 // far above any reply; sums of these cannot overflow
	usageModelMax  = 128
	usageAhead     = 24 * time.Hour
)

func usageCount(n ...int64) bool {
	for _, v := range n {
		if v < 0 || v > usageTokensMax {
			return false
		}
	}
	return true
}

// usageLine is the part of an assistant record that says what the reply used.
type usageLine struct {
	Type       string `json:"type"`
	Timestamp  string `json:"timestamp"`
	SessionID  string `json:"sessionId"`
	IsAPIError bool   `json:"isApiErrorMessage"`
	Message    struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage *struct {
			Input         int64 `json:"input_tokens"`
			Output        int64 `json:"output_tokens"`
			CacheRead     int64 `json:"cache_read_input_tokens"`
			CacheCreation int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

var (
	usageMark     = []byte(`"usage"`)
	assistantMark = []byte(`"assistant"`)
)

// ScanUsage implements provider.UsageScanner. Claude Code writes a record
// per content block of a reply, each with the reply's id and its usage as
// it stood then; they are all returned, in the order of the file, and the
// ledger takes the largest of each counter.
func (Provider) ScanUsage(path string, offset int64) ([]ledger.Reply, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, offset, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, offset, errors.New("not a session file")
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, offset, err
	}
	session := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	r := bufio.NewReaderSize(f, 256<<10)
	var out []ledger.Reply
	next := offset
	for next-offset < usageScanBytes {
		var line []byte
		long := false
		var n int64
		var rerr error
		for {
			chunk, e := r.ReadSlice('\n')
			n += int64(len(chunk))
			if !long {
				if len(line)+len(chunk) > usageLineMax {
					long, line = true, nil
				} else {
					line = append(line, chunk...)
				}
			}
			if e == bufio.ErrBufferFull {
				continue
			}
			rerr = e
			break
		}
		if rerr != nil {
			// The end of the file, in the middle of a line when n > 0: it
			// is still being written and is read next time.
			break
		}
		next += n
		if long || !bytes.Contains(line, usageMark) || !bytes.Contains(line, assistantMark) {
			continue
		}
		var e usageLine
		if json.Unmarshal(line, &e) != nil || e.Type != "assistant" || e.IsAPIError {
			continue
		}
		m := e.Message
		if m.ID == "" || m.Usage == nil || m.Model == "" || m.Model == "<synthetic>" {
			continue
		}
		at := parseTime(e.Timestamp)
		if len(m.Model) > usageModelMax || at.After(time.Now().Add(usageAhead)) ||
			!usageCount(m.Usage.Input, m.Usage.Output, m.Usage.CacheRead, m.Usage.CacheCreation) {
			continue
		}
		out = append(out, ledger.Reply{
			ID: m.ID, SessionID: firstNonEmptyStr(e.SessionID, session), Model: m.Model, At: at,
			Input: m.Usage.Input, Output: m.Usage.Output, CacheRead: m.Usage.CacheRead, CacheWrite: m.Usage.CacheCreation,
		})
	}
	return out, next, nil
}

func firstNonEmptyStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
