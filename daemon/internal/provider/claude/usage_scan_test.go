package claude

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"
)

func usageRecord(id, model, ts string, in, out int) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"sessionId":"sess-1","message":{"id":%q,"role":"assistant","model":%q,"content":[{"type":"text","text":"x"}],"usage":{"input_tokens":%d,"output_tokens":%d,"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d}}}`, ts, id, model, in, out, in*10, in*2)
}

func TestScanUsage(t *testing.T) {
	const ts = "2026-12-13T15:00:00Z"
	lines := []string{
		`{"type":"user","timestamp":"2026-12-13T14:59:00Z","message":{"role":"user","content":"what is my usage"}}`,
		usageRecord("m1", "qwen3.8-flash-next", ts, 100, 5),
		usageRecord("m1", "qwen3.8-flash-next", ts, 100, 40),
		`{"type":"assistant","isApiErrorMessage":true,"timestamp":"` + ts + `","message":{"id":"err","model":"qwen3.8-flash-next","usage":{"input_tokens":9,"output_tokens":9}}}`,
		`{"type":"assistant","timestamp":"` + ts + `","message":{"id":"syn","model":"<synthetic>","usage":{"input_tokens":9,"output_tokens":9}}}`,
		`{"type":"assistant","timestamp":"` + ts + `","message":{"id":"nousage","model":"qwen3.8-flash-next"}}`,
		`{"type":"attachment","timestamp":"` + ts + `","attachment":{"content":"about \"usage\" and the \"assistant\""}}`,
		`{"type":"user","timestamp":"` + ts + `","message":{"role":"user","content":"` + strings.Repeat("i", usageLineMax) + `"}}`,
		usageRecord("m2", "qwen3.8-flash-next", ts, 7, 3),
	}
	whole := strings.Join(lines, "\n") + "\n"
	path := filepath.Join(t.TempDir(), "file-session.jsonl")
	// The last record is still being written: no newline yet.
	partial := usageRecord("m3", "qwen3.8-flash-next", ts, 1, 1)
	if err := os.WriteFile(path, []byte(whole+partial[:40]), 0o600); err != nil {
		t.Fatal(err)
	}
	got, next, err := Provider{}.ScanUsage(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != "m1" || got[1].Output != 40 || got[2].ID != "m2" {
		t.Fatalf("replies = %+v", got)
	}
	r := got[2]
	want, _ := time.Parse(time.RFC3339, ts)
	if r.Model != "qwen3.8-flash-next" || r.SessionID != "sess-1" || !r.At.Equal(want) || r.Input != 7 || r.Output != 3 || r.CacheRead != 70 || r.CacheWrite != 14 {
		t.Errorf("reply = %+v", r)
	}
	if next != int64(len(whole)) {
		t.Errorf("next = %d, want %d: the unfinished line is for the next reading", next, len(whole))
	}

	// The rest of the line arrives; the next reading starts where the last
	// stopped and finds only the new reply.
	if err := os.WriteFile(path, []byte(whole+partial+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, next2, err := Provider{}.ScanUsage(path, next)
	if err != nil || len(got) != 1 || got[0].ID != "m3" || next2 != int64(len(whole)+len(partial)+1) {
		t.Fatalf("second reading: %+v next=%d err=%v", got, next2, err)
	}
	if got, next3, _ := (Provider{}).ScanUsage(path, next2); len(got) != 0 || next3 != next2 {
		t.Errorf("a reading at the end: %+v next=%d", got, next3)
	}
	if _, _, err := (Provider{}).ScanUsage(filepath.Join(t.TempDir(), "missing.jsonl"), 0); err == nil {
		t.Error("a missing file gave no error")
	}
}

// A record without a session id is of the session the file is named after.
func TestScanUsageNamesTheSessionAfterTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "abc-123.jsonl")
	line := `{"type":"assistant","timestamp":"2026-12-13T15:00:00Z","message":{"id":"m1","model":"m","usage":{"input_tokens":1,"output_tokens":1}}}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	got, _, _ := Provider{}.ScanUsage(path, 0)
	if len(got) != 1 || got[0].SessionID != "abc-123" {
		t.Errorf("replies = %+v", got)
	}
}

func TestUsageFiles(t *testing.T) {
	store := t.TempDir()
	now := time.Now()
	files := map[string]time.Time{
		"-w/s1.jsonl":                        now,
		"-w/s1/subagents/agent-a1.jsonl":     now,
		"-w/old.jsonl":                       now.Add(-90 * 24 * time.Hour),
		"-w/s1/subagents/agent-a1.meta.json": now,
		"-other/s2.jsonl":                    now,
	}
	for rel, mt := range files {
		p := filepath.Join(store, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	for _, f := range (Provider{}).UsageFiles(store, now.Add(-45*24*time.Hour)) {
		rel, _ := filepath.Rel(store, f.Path)
		got = append(got, rel)
		if f.Size != 3 {
			t.Errorf("%s: size %d", rel, f.Size)
		}
	}
	sort.Strings(got)
	if strings.Join(got, " ") != "-other/s2.jsonl -w/s1.jsonl -w/s1/subagents/agent-a1.jsonl" {
		t.Errorf("files = %v", got)
	}
	if len((Provider{}).UsageFiles(filepath.Join(store, "nowhere"), time.Time{})) != 0 {
		t.Error("a store that is not there has files")
	}
}

// A record whose figures cannot be figures is not counted: it would stay in
// the ledger and on every phone.
func TestScanUsageLeavesOutWhatIsNoRecord(t *testing.T) {
	const ts = "2026-12-13T15:00:00Z"
	rec := func(id, model, at string, in int64) string {
		return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"id":%q,"model":%q,"usage":{"input_tokens":%d,"output_tokens":1}}}`, at, id, model, in)
	}
	lines := []string{
		rec("ok1", "local-model", ts, 10),
		rec("negative", "local-model", ts, -9000000000000000000),
		rec("huge", "local-model", ts, 9000000000000000000),
		rec("longname", strings.Repeat("m", usageModelMax+1), ts, 10),
		rec("tomorrow", "local-model", time.Now().Add(72*time.Hour).UTC().Format(time.RFC3339), 10),
		rec("ok2", strings.Repeat("m", usageModelMax), ts, 10),
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, _, err := Provider{}.ScanUsage(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range got {
		ids = append(ids, r.ID)
	}
	if strings.Join(ids, " ") != "ok1 ok2" {
		t.Fatalf("counted %v", ids)
	}
}

// Only a plain file is a session file. A link or a pipe with the name is
// neither listed nor opened: a pipe would hold the reader for good.
func TestUsageScanReadsPlainFilesOnly(t *testing.T) {
	store := t.TempDir()
	dir := filepath.Join(store, "-w")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(dir, "real.jsonl")
	if err := os.WriteFile(real, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.jsonl")
	if err := os.Symlink("/dev/zero", link); err != nil {
		t.Skip(err)
	}
	pipe := filepath.Join(dir, "pipe.jsonl")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Skip(err)
	}
	files := Provider{}.UsageFiles(store, time.Now().Add(-time.Hour))
	if len(files) != 1 || files[0].Path != real {
		t.Fatalf("listed %+v", files)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := Provider{}.ScanUsage(link, 0)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a link to a device was read")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reading a link to a device did not return")
	}
}

func TestStatusLineResetTimeThatIsNoTime(t *testing.T) {
	for name, at := range map[string]string{
		"beyond the year 9999":     `253402300800`,
		"far beyond, milliseconds": `99999999999999999`,
		"written as text":          `"253402300800"`,
		"long before the CLI":      `86400`,
	} {
		feed, err := Provider{}.ParseStatusLine([]byte(`{"session_id":"s1","rate_limits":{"five_hour":{"used_percentage":9,"resets_at":` + at + `}}}`))
		if err != nil || feed.RateLimits == nil || feed.RateLimits.Primary == nil {
			t.Errorf("%s: %+v %v", name, feed, err)
			continue
		}
		w := feed.RateLimits.Primary
		if !w.ResetsAt.IsZero() || w.UsedPercent != 9 {
			t.Errorf("%s: %+v", name, w)
		}
		if _, err := json.Marshal(w); err != nil {
			t.Errorf("%s: cannot be written out: %v", name, err)
		}
	}
}
