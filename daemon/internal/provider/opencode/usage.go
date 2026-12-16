package opencode

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/ledger"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

var (
	_ provider.UsageScanner = Provider{}
	_ provider.ModelGrouper = Provider{}
)

// usageBatch is how many replies one ScanUsage call reads.
const usageBatch = 500

// usageGrace is how long a reply may stay unfinished and still be waited
// for. One that is older was cut off (the CLI was killed) and never ends.
const usageGrace = 10 * time.Minute

// ModelGroup implements provider.ModelGrouper.
func (Provider) ModelGroup(model string) (group, label string) {
	if service, name, ok := strings.Cut(model, "/"); ok {
		return serviceName(service), name
	}
	return "", model
}

// UsageFiles names the database of a data folder as the one thing to read
// usage from. Where a file has a size and a place reached in it, the
// database has the number of its newest message row and the row reached.
func (Provider) UsageFiles(store string, since time.Time) []provider.UsageFile {
	path := filepath.Join(store, dbFile)
	var mod time.Time
	for _, p := range []string{path, path + "-wal"} {
		if st, err := os.Stat(p); err == nil && st.ModTime().After(mod) {
			mod = st.ModTime()
		}
	}
	if mod.IsZero() || mod.Before(since) {
		return nil
	}
	var last int64
	err := storeFor(path).query(func(ctx context.Context, db *sql.DB) error {
		return db.QueryRowContext(ctx, `select coalesce(max(rowid),0) from session_message`).Scan(&last)
	})
	if err != nil || last == 0 {
		return nil
	}
	return []provider.UsageFile{{Path: path, Size: last, ModTime: mod}}
}

// ScanUsage reads the finished replies in the message rows after offset.
// The CLI records what each reply used and what it cost; a reply that is
// still being written is where the reading stops for now.
func (Provider) ScanUsage(path string, offset int64) ([]ledger.Reply, int64, error) {
	var out []ledger.Reply
	next := offset
	err := storeFor(path).query(func(ctx context.Context, db *sql.DB) error {
		var last int64
		if err := db.QueryRowContext(ctx, `select coalesce(max(rowid),0) from session_message`).Scan(&last); err != nil {
			return err
		}
		rows, err := db.QueryContext(ctx, `select rowid, id, session_id, time_created, data from session_message where rowid > ? and type = 'assistant' order by rowid limit ?`, offset, usageBatch)
		if err != nil {
			return err
		}
		defer rows.Close()
		n := 0
		for rows.Next() {
			var rowid, created int64
			var id, session, data string
			if err := rows.Scan(&rowid, &id, &session, &created, &data); err != nil {
				continue
			}
			n++
			var a struct {
				assistantData
				Time struct {
					Completed int64 `json:"completed"`
				} `json:"time"`
			}
			_ = json.Unmarshal([]byte(data), &a)
			if a.Time.Completed == 0 && a.Finish == "" {
				if time.Since(ms(created)) < usageGrace {
					// Still being written: read again from here later.
					return nil
				}
				next = rowid
				continue
			}
			next = rowid
			if a.Tokens == nil || a.Model.name() == "" {
				continue
			}
			at := a.Time.Completed
			if at == 0 {
				at = created
			}
			// Reasoning is counted apart from the rest of the output and
			// priced as output: here it is output.
			out = append(out, ledger.Reply{ID: id, SessionID: session, Model: a.Model.name(), At: ms(at), Input: a.Tokens.Input, Output: a.Tokens.Output + a.Tokens.Reasoning, CacheRead: a.Tokens.Cache.Read, CacheWrite: a.Tokens.Cache.Write, Cost: a.Cost})
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if n < usageBatch {
			// No reply is left after the last one read: the rows that
			// follow, if any, are of other kinds.
			next = last
		}
		return nil
	})
	if err != nil {
		return nil, offset, err
	}
	return out, next, nil
}
