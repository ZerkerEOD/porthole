// Package opencode is the integration for OpenCode 2.x, which keeps its
// sessions in a SQLite database and not in transcript files. The daemon
// reads that database, never writes it, and copies nothing out of it.
package opencode

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	_ "modernc.org/sqlite" // the "sqlite" database/sql driver, in Go
)

// dbFile is the database in a data folder.
const dbFile = "opencode.db"

// queryTimeout bounds one statement. Statements are short: a long read
// would hold back the CLI's own checkpoints.
const queryTimeout = 3 * time.Second

// maxSessions bounds how many sessions of one database are kept in memory,
// newest first.
const maxSessions = 2000

// sessionID is what a session id looks like. It is part of references,
// of session keys and, later, of request paths.
var sessionID = regexp.MustCompile(`^ses_[A-Za-z0-9]{1,64}$`)

// The columns this build reads. A database without one of them is from a
// version of the CLI the daemon does not know, and is left alone.
var wantColumns = map[string][]string{
	"session_v2":      {"id", "parent_id", "directory", "title", "agent", "model", "cost", "tokens_input", "tokens_output", "tokens_reasoning", "tokens_cache_read", "tokens_cache_write", "time_created", "time_updated", "time_busy", "time_idle"},
	"session_message": {"id", "session_id", "type", "seq", "time_created", "time_updated", "data"},
	"session_part":    {"message_id", "session_id", "ordinal", "type", "call_id", "time_created", "time_updated", "data"},
}

// errSchema is returned for a database whose tables are not the ones this
// build reads.
var errSchema = errors.New("the database is not one this version reads")

// ref names one session for the registry: the real path of the database,
// "#", the session id. Only this package takes it apart.
func ref(dbPath, id string) string { return dbPath + "#" + id }

// parseRef splits a reference; ok is false for anything else.
func parseRef(r string) (dbPath, id string, ok bool) {
	i := strings.LastIndexByte(r, '#')
	if i < 0 {
		return "", "", false
	}
	dbPath, id = r[:i], r[i+1:]
	if filepath.Base(dbPath) != dbFile || !filepath.IsAbs(dbPath) || !sessionID.MatchString(id) {
		return "", "", false
	}
	return dbPath, id, true
}

// row is one session as its database row describes it.
type row struct {
	ID, ParentID, Dir, Title, Agent string
	ProviderID, ModelID, Variant    string
	Cost                            float64
	Created, Updated, Busy, Idle    int64 // unix milliseconds; 0 when not set
	// Bytes is the size of the session's messages, Prompts how many of
	// them a person wrote.
	Bytes, Prompts int64
	// From are the folders the session was in before it moved to Dir.
	From []string
}

// busy reports whether a turn is in progress: one began and none ended
// since.
func (r *row) busy() bool { return r.Busy > 0 && r.Busy > r.Idle }

// model names the session's model as "service/model".
func (r *row) model() string { return modelName(r.ProviderID, r.ModelID) }

// effort is the variant of the model the session is set to. A model that
// was given none is on its default, which is not an effort to name.
func (r *row) effort() string {
	if r.Variant == "default" || !provider.SafeArg(r.Variant) {
		return ""
	}
	return r.Variant
}

// lastActive is when the session last did work: the start or the end of
// its latest turn, or its creation when it never had one.
func (r *row) lastActive() time.Time {
	return ms(max(r.Busy, r.Idle, r.Created))
}

// stamp changes whenever what a session card shows may have.
func (r *row) stamp() string {
	return fmt.Sprintf("%d|%d|%d|%d|%s|%s|%s|%s|%s", r.Updated, r.Busy, r.Idle, r.Bytes, r.Title, r.Agent, r.ProviderID, r.ModelID, r.Variant)
}

func ms(v int64) time.Time {
	if v <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(v)
}

func modelName(providerID, modelID string) string {
	switch {
	case modelID == "":
		return ""
	case providerID == "":
		return modelID
	}
	return providerID + "/" + modelID
}

// modelRef is the {"id","providerID","variant"} object the CLI writes.
type modelRef struct {
	ID         string `json:"id"`
	ProviderID string `json:"providerID"`
	Variant    string `json:"variant"`
}

func (m modelRef) name() string { return modelName(m.ProviderID, m.ID) }

// store is one database, opened read-only. Every statement goes through
// its one connection, one at a time.
type store struct {
	path string

	mu  sync.Mutex
	db  *sql.DB
	fi  os.FileInfo // the file the connection was opened on
	bad error       // why the database is not read, and until when
	ret time.Time

	// What the files looked like when the sessions were last read, and the
	// sessions as they were then.
	gen      string
	sessions map[string]*row
	order    []*row // newest first
	// children are the sessions a session started (its subagents), oldest
	// first, and jobs the background work it is recorded as waiting for.
	children map[string][]*row
	jobs     map[string][]job
}

// job is background work a session started and has not had the result of:
// a subagent, which is a session of its own (Child), or a shell command.
// The CLI drops the record when the work reports back, so one that is
// still there is still expected. It also stays when the server that ran it
// is gone; see live.
type job struct {
	Owner, Child, Kind, Title string
	Created, Updated          int64 // unix milliseconds
}

// jobSubagent is the kind of a job that is a subagent.
const jobSubagent = "subagent"

var (
	storesMu sync.Mutex
	stores   = map[string]*store{}
)

// storeFor returns the store of the database at dbPath (a real path).
func storeFor(dbPath string) *store {
	storesMu.Lock()
	defer storesMu.Unlock()
	s := stores[dbPath]
	if s == nil {
		s = &store{path: dbPath}
		stores[dbPath] = s
	}
	return s
}

// dsn opens the database for reading only: no write, no checkpoint and no
// change of its journal can come from this connection. It is not opened
// "immutable": the CLI writes to it while it is read.
func dsn(path string) string {
	u := url.URL{Scheme: "file", Opaque: (&url.URL{Path: path}).EscapedPath()}
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(1000)")
	q.Add("_pragma", "query_only(1)")
	u.RawQuery = q.Encode()
	return u.String()
}

// open makes sure the connection is to the file that is at path now. The
// caller holds s.mu.
func (s *store) open() error {
	st, err := os.Stat(s.path)
	if err != nil {
		s.close()
		return err
	}
	if s.db != nil && s.fi != nil && os.SameFile(s.fi, st) {
		return nil
	}
	if s.bad != nil && time.Now().Before(s.ret) && s.fi != nil && os.SameFile(s.fi, st) {
		return s.bad
	}
	s.close()
	db, err := sql.Open("sqlite", dsn(s.path))
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	s.fi = st
	if err := checkSchema(db); err != nil {
		db.Close()
		// Looked at again in a while: the CLI may have been updated, or
		// may only just be creating its tables.
		s.bad, s.ret = err, time.Now().Add(time.Minute)
		return err
	}
	s.db, s.bad = db, nil
	s.gen, s.sessions, s.order = "", nil, nil
	return nil
}

func (s *store) close() {
	if s.db != nil {
		s.db.Close()
	}
	s.db, s.fi = nil, nil
}

func checkSchema(db *sql.DB) error {
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()
	for table, cols := range wantColumns {
		rows, err := db.QueryContext(ctx, "select name from pragma_table_info(?)", table)
		if err != nil {
			return err
		}
		have := map[string]bool{}
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err == nil {
				have[n] = true
			}
		}
		rows.Close()
		for _, c := range cols {
			if !have[c] {
				return fmt.Errorf("%w: %s has no column %s", errSchema, table, c)
			}
		}
	}
	return nil
}

// fileGen says what the database files look like. Every commit grows or
// restarts the write-ahead log, so this changes with each one, at no cost
// to the database.
func fileGen(path string) string {
	var sb strings.Builder
	for _, p := range []string{path, path + "-wal"} {
		if st, err := os.Stat(p); err == nil {
			fmt.Fprintf(&sb, "%d.%d|", st.Size(), st.ModTime().UnixNano())
		} else {
			sb.WriteString("-|")
		}
	}
	return sb.String()
}

// snapshot returns the sessions of the database, read again only when its
// files changed. The map and its rows are not to be modified.
func (s *store) snapshot() (map[string]*row, []*row, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.open(); err != nil {
		return nil, nil, err
	}
	gen := fileGen(s.path)
	if s.sessions != nil && gen == s.gen {
		return s.sessions, s.order, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `select id, coalesce(parent_id,''), directory, coalesce(title,''), coalesce(agent,''), coalesce(model,''),
		cost, time_created, time_updated, coalesce(time_busy,0), coalesce(time_idle,0)
		from session_v2 order by time_updated desc limit ?`, maxSessions)
	if err != nil {
		return nil, nil, err
	}
	sessions := map[string]*row{}
	var order []*row
	for rows.Next() {
		var r row
		var model string
		if err := rows.Scan(&r.ID, &r.ParentID, &r.Dir, &r.Title, &r.Agent, &model, &r.Cost, &r.Created, &r.Updated, &r.Busy, &r.Idle); err != nil {
			continue
		}
		if !sessionID.MatchString(r.ID) {
			continue
		}
		var m modelRef
		if json.Unmarshal([]byte(model), &m) == nil {
			r.ProviderID, r.ModelID, r.Variant = m.ProviderID, m.ID, m.Variant
		}
		sessions[r.ID] = &r
		order = append(order, &r)
	}
	if err := rows.Close(); err != nil {
		return nil, nil, err
	}
	sizes, err := s.db.QueryContext(ctx, `select session_id, sum(length(data)), sum(type = 'user') from session_message group by session_id`)
	if err != nil {
		return nil, nil, err
	}
	for sizes.Next() {
		var id string
		var bytes, prompts int64
		if err := sizes.Scan(&id, &bytes, &prompts); err == nil {
			if r := sessions[id]; r != nil {
				r.Bytes, r.Prompts = bytes, prompts
			}
		}
	}
	if err := sizes.Close(); err != nil {
		return nil, nil, err
	}
	moves, err := s.db.QueryContext(ctx, `select session_id, coalesce(json_extract(data, '$.previous.location.directory'), '') from session_message where type = 'location-switched'`)
	if err != nil {
		return nil, nil, err
	}
	for moves.Next() {
		var id, from string
		if err := moves.Scan(&id, &from); err == nil && from != "" {
			if r := sessions[id]; r != nil && !slices.Contains(r.From, from) {
				r.From = append(r.From, from)
			}
		}
	}
	if err := moves.Close(); err != nil {
		return nil, nil, err
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i].lastActive().After(order[j].lastActive()) })
	children := map[string][]*row{}
	for _, r := range order {
		if r.ParentID != "" {
			children[r.ParentID] = append(children[r.ParentID], r)
		}
	}
	for _, c := range children {
		sort.SliceStable(c, func(i, j int) bool { return c[i].Created < c[j].Created })
	}
	s.gen, s.sessions, s.order, s.children, s.jobs = gen, sessions, order, children, readJobs(ctx, s.db, sessions)
	return sessions, order, nil
}

// readJobs reads the background work the database records as running. A
// database from before the CLI kept such records has none, which is not an
// error: its sessions are read as before.
func readJobs(ctx context.Context, db *sql.DB, sessions map[string]*row) map[string][]job {
	rows, err := db.QueryContext(ctx, `select session_id, coalesce(child_session_id,''), kind, coalesce(title,''), time_created, time_updated
		from job where status = 'running' order by time_created limit ?`, maxJobs)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[string][]job{}
	for rows.Next() {
		var j job
		if err := rows.Scan(&j.Owner, &j.Child, &j.Kind, &j.Title, &j.Created, &j.Updated); err != nil {
			continue
		}
		if sessions[j.Owner] == nil || (j.Child != "" && !sessionID.MatchString(j.Child)) {
			continue
		}
		out[j.Owner] = append(out[j.Owner], j)
	}
	return out
}

// maxJobs bounds how many records of background work are read.
const maxJobs = 500

// family returns the subagents and the background work of every session,
// as of the last snapshot. Neither map is to be modified.
func (s *store) family() (all map[string]*row, children map[string][]*row, jobs map[string][]job, err error) {
	all, _, err = s.snapshot()
	if err != nil {
		return nil, nil, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return all, s.children, s.jobs, nil
}

// session returns one session's row.
func (s *store) session(id string) (*row, error) {
	all, _, err := s.snapshot()
	if err != nil {
		return nil, err
	}
	r := all[id]
	if r == nil {
		return nil, os.ErrNotExist
	}
	return r, nil
}

// prompts returns the text of a session's first and last prompt.
func (s *store) prompts(id string) (first, last string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.open(); err != nil {
		return "", ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()
	one := func(order string) string {
		var data string
		if err := s.db.QueryRowContext(ctx, "select data from session_message where session_id = ? and type = 'user' order by seq "+order+" limit 1", id).Scan(&data); err != nil {
			return ""
		}
		var u struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal([]byte(data), &u)
		return u.Text
	}
	return one("asc"), one("desc")
}

// query runs fn with the connection, one caller at a time.
func (s *store) query(fn func(ctx context.Context, db *sql.DB) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.open(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()
	return fn(ctx, s.db)
}
