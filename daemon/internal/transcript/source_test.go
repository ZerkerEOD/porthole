package transcript

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readAll(t *testing.T, s Source) (lines []string, resets int) {
	t.Helper()
	if err := s.Read(func() { resets++; lines = nil }, func(line []byte) error {
		lines = append(lines, string(line))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return lines, resets
}

// A file source delivers each line once, and everything again after the
// file was replaced by a shorter one.
func TestFileSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	src := NewFileSource(path, 0)
	if err := src.Read(nil, func([]byte) error { return nil }); err == nil {
		t.Fatal("reading a file that does not exist gave no error")
	}
	if err := os.WriteFile(path, []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if lines, resets := readAll(t, src); strings.Join(lines, ",") != "one,two" || resets != 0 {
		t.Fatalf("first read: %v, %d resets", lines, resets)
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	fmt.Fprintln(f, "three")
	f.Close()
	if lines, resets := readAll(t, src); strings.Join(lines, ",") != "three" || resets != 0 {
		t.Fatalf("second read: %v, %d resets", lines, resets)
	}
	if err := os.WriteFile(path, []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if lines, resets := readAll(t, src); strings.Join(lines, ",") != "new" || resets != 1 {
		t.Fatalf("after truncation: %v, %d resets", lines, resets)
	}
}

// With a tail, a long file is read from near its end and the line the cut
// falls in is dropped; a short one is read whole; and a file that started
// over is read whole, cut or not.
func TestFileSourceTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	var sb strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&sb, "line-%03d-%s\n", i, strings.Repeat("x", 90))
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	// 100 lines of 100 bytes; the last 250 bytes hold two whole lines and
	// half of a third.
	src := NewFileSource(path, 250)
	lines, _ := readAll(t, src)
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "line-098-") || !strings.HasPrefix(lines[1], "line-099-") {
		t.Fatalf("tail read %d lines: %.20q...", len(lines), lines)
	}
	if lines, _ := readAll(t, NewFileSource(path, 1<<20)); len(lines) != 100 {
		t.Fatalf("a file shorter than the tail gave %d lines", len(lines))
	}
	if err := os.WriteFile(path, []byte("a\nb\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if lines, resets := readAll(t, src); strings.Join(lines, ",") != "a,b" || resets != 1 {
		t.Fatalf("after the file started over: %v, %d resets", lines, resets)
	}
}
