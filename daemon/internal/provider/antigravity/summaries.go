package antigravity

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// workspace is what the CLI's own index knows about a conversation that its
// transcript does not record.
type workspace struct {
	Cwd    string
	Branch string
	Title  string
}

// The index is read from three files under antigravity-cli, most complete
// first:
//
//   - *_summaries_proto.pb, a protobuf list of every conversation, rewritten
//     after each turn;
//   - cache/conversation_metadata.json, the same as JSON but only refreshed
//     when the terminal UI starts;
//   - cache/last_conversations.json, the newest conversation of each
//     directory.
//
// None of them is documented, so each is read defensively and a file that no
// longer looks as expected contributes nothing.
type index struct {
	stamp string
	byID  map[string]workspace
}

var (
	indexMu sync.Mutex
	indexes = map[string]*index{}
)

func indexFiles(home string) []string {
	files, _ := filepath.Glob(filepath.Join(home, "*_summaries_proto.pb"))
	return append(files, filepath.Join(home, "cache", "conversation_metadata.json"), filepath.Join(home, "cache", "last_conversations.json"))
}

// workspaceOf looks a conversation up in the index of home, re-reading the
// index files only when one of them changed.
func workspaceOf(home, id string) workspace {
	files := indexFiles(home)
	var sb strings.Builder
	for _, f := range files {
		if st, err := os.Stat(f); err == nil {
			fmt.Fprintf(&sb, "%s|%d|%d|", f, st.ModTime().UnixNano(), st.Size())
		}
	}
	stamp := sb.String()
	indexMu.Lock()
	defer indexMu.Unlock()
	ix := indexes[home]
	if ix == nil || ix.stamp != stamp {
		ix = &index{stamp: stamp, byID: map[string]workspace{}}
		// Least complete first, so the fuller sources overwrite.
		readLastConversations(filepath.Join(home, "cache", "last_conversations.json"), ix.byID)
		readMetadata(filepath.Join(home, "cache", "conversation_metadata.json"), ix.byID)
		for _, f := range files {
			if strings.HasSuffix(f, ".pb") {
				readSummaries(f, ix.byID)
			}
		}
		indexes[home] = ix
	}
	return ix.byID[id]
}

// merge keeps what is already known where w says nothing.
func merge(m map[string]workspace, id string, w workspace) {
	if id == "" {
		return
	}
	old := m[id]
	m[id] = workspace{Cwd: firstNonEmpty(w.Cwd, old.Cwd), Branch: firstNonEmpty(w.Branch, old.Branch), Title: firstNonEmpty(w.Title, old.Title)}
}

// uriPath turns a file:// URI into a path; anything else is not a directory
// on this machine.
func uriPath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || !filepath.IsAbs(u.Path) {
		return ""
	}
	return filepath.Clean(u.Path)
}

func readLastConversations(path string, into map[string]workspace) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var byDir map[string]string
	if json.Unmarshal(b, &byDir) != nil {
		return
	}
	for dir, id := range byDir {
		if filepath.IsAbs(dir) {
			merge(into, id, workspace{Cwd: filepath.Clean(dir)})
		}
	}
}

func readMetadata(path string, into map[string]workspace) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var doc struct {
		Conversations map[string]struct {
			Summary struct {
				Title         string
				WorkspaceURIs []string
			} `json:"summary"`
		} `json:"conversations"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return
	}
	for id, c := range doc.Conversations {
		w := workspace{Title: firstLine(c.Summary.Title, 120)}
		if len(c.Summary.WorkspaceURIs) > 0 {
			w.Cwd = uriPath(c.Summary.WorkspaceURIs[0])
		}
		merge(into, id, w)
	}
}

// readSummaries decodes the summaries file by field number:
//
//	1 (repeated) { 1: conversation id
//	               2: { 1: title
//	                    9: { 1: workspace URI, 4: git branch } } }
func readSummaries(path string, into map[string]workspace) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	pbEach(b, func(num int, entry []byte) {
		if num != 1 {
			return
		}
		var id string
		var w workspace
		pbEach(entry, func(num int, v []byte) {
			switch num {
			case 1:
				id = string(v)
			case 2:
				pbEach(v, func(num int, v []byte) {
					switch num {
					case 1:
						w.Title = firstLine(string(v), 120)
					case 9:
						pbEach(v, func(num int, v []byte) {
							switch num {
							case 1:
								w.Cwd = uriPath(string(v))
							case 4:
								w.Branch = string(v)
							}
						})
					}
				})
			}
		})
		if len(id) == 36 && strings.Count(id, "-") == 4 {
			merge(into, id, w)
		}
	})
}

// pbEach calls fn for every length-delimited field of a protobuf message and
// skips the others. It stops quietly at anything that is not valid wire
// format.
func pbEach(b []byte, fn func(num int, v []byte)) {
	for len(b) > 0 {
		tag, n := pbVarint(b)
		if n == 0 || tag>>3 == 0 {
			return
		}
		b = b[n:]
		switch tag & 7 {
		case 0: // varint
			_, n := pbVarint(b)
			if n == 0 {
				return
			}
			b = b[n:]
		case 1: // 64-bit
			if len(b) < 8 {
				return
			}
			b = b[8:]
		case 5: // 32-bit
			if len(b) < 4 {
				return
			}
			b = b[4:]
		case 2: // length-delimited
			l, n := pbVarint(b)
			if n == 0 || l > uint64(len(b)-n) {
				return
			}
			fn(int(tag>>3), b[n:n+int(l)])
			b = b[n+int(l):]
		default:
			return
		}
	}
}

// pbVarint decodes a base-128 varint and returns how many bytes it took, 0
// when b does not start with one.
func pbVarint(b []byte) (v uint64, n int) {
	for i := 0; i < len(b) && i < 10; i++ {
		v |= uint64(b[i]&0x7f) << (7 * uint(i))
		if b[i]&0x80 == 0 {
			return v, i + 1
		}
	}
	return 0, 0
}
