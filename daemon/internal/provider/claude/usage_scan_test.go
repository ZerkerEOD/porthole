package claude

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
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
