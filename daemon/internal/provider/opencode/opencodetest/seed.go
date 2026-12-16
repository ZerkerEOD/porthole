// Package opencodetest builds an OpenCode database for tests: the CLI's own
// definition of the tables the daemon reads, and one recorded session.
package opencodetest

import (
	"database/sql"
	"embed"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite" // the "sqlite" database/sql driver
)

// The fixture session was recorded from OpenCode 2.5.1 in a scratch
// repository: a prompt that needed an approval for a shell command, a
// plain reply, switches of agent and model, an interrupted turn and a
// question with two parts.
const (
	Session = "ses_d8139b755ffeHX7f7TsqrnfUvm"
	Cwd     = "/home/dev/scratch"
	// File is the name of the database in a data folder.
	File = "opencode.db"
)

//go:embed testdata/schema.sql testdata/session.sql
var data embed.FS

// Seed creates a database with the fixture session in dir and returns its
// path and a connection that writes to it as the CLI's would: in WAL mode,
// open until the test ends or closes it.
func Seed(t *testing.T, dir string) (string, *sql.DB) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, File)
	w, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(2000)")
	if err != nil {
		t.Fatal(err)
	}
	w.SetMaxOpenConns(1)
	t.Cleanup(func() { w.Close() })
	for _, f := range []string{"testdata/schema.sql", "testdata/session.sql"} {
		b, err := data.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Exec(string(b)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	return path, w
}
