package opencode

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"

	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// cursorSlack is how far before the latest row read the next read begins,
// in milliseconds. Rows carry the time their writer took before it wrote,
// so one committed a moment later can carry an earlier time; what is read
// twice is recognised and not delivered again.
const cursorSlack = 2000

// tailMessages is how many of a session's latest messages a source that
// only has to say what the session is doing now starts from.
const tailMessages = 30

// record is one line a source hands the parser: a message, a part of an
// assistant message, or what the session row says the session is doing.
// The format is this package's own; nothing else reads it.
type record struct {
	// K is "msg", "part" or "status".
	K string `json:"k"`
	// ID is the message's id, for a part the id of its message.
	ID   string `json:"id,omitempty"`
	Type string `json:"type,omitempty"`
	Ord  int    `json:"ord,omitempty"`
	Call string `json:"call,omitempty"`
	// TS is when the row was written, in unix milliseconds.
	TS int64 `json:"ts,omitempty"`
	// Final marks a message that is complete, and a part nothing more will
	// be written to. A tool part comes twice: when it is called, and final.
	Final bool `json:"final,omitempty"`
	// Model is the model of the message a part belongs to.
	Model  string          `json:"model,omitempty"`
	Status string          `json:"status,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

// msgData is what the source itself reads of a message's data.
type msgData struct {
	Time struct {
		Completed int64 `json:"completed"`
	} `json:"time"`
	Finish string   `json:"finish"`
	Model  modelRef `json:"model"`
}

// partData is what the source itself reads of a part's data.
type partData struct {
	Text string `json:"text"`
	Time struct {
		Completed int64 `json:"completed"`
	} `json:"time"`
	State struct {
		Status string          `json:"status"`
		Input  json.RawMessage `json:"input"`
	} `json:"state"`
}

type msgState struct {
	seq      int64
	typ      string
	sent     bool // the message line went out
	sentDone bool // and the line that says it is complete
	done     bool
	model    string
}

type partKey struct {
	msg string
	ord int
}

// How much of a part went out.
const (
	partCalled = 1 // a tool part: the call
	partFinal  = 2
)

// source reads one session out of a store.
type source struct {
	st   *store
	id   string
	tail bool

	begun  bool
	cursor int64 // the latest time_updated of a message read so far
	count  int64 // the session's messages at the last read
	msgs   map[string]*msgState
	parts  map[partKey]int
	status string // the last status that went out
}

func newSource(st *store, id string, tail bool) *source {
	return &source{st: st, id: id, tail: tail, msgs: map[string]*msgState{}, parts: map[partKey]int{}}
}

func (s *source) reset() {
	s.begun, s.cursor, s.count, s.status = false, 0, 0, ""
	s.msgs, s.parts = map[string]*msgState{}, map[partKey]int{}
}

// keep returns a function that puts the source back as it is now. A read
// marks messages and parts as delivered while it collects them; one that
// fails delivers nothing, so what it marked must be unmarked, or the next
// read would pass those records over.
func (s *source) keep() func() {
	was := *s
	was.msgs = make(map[string]*msgState, len(s.msgs))
	for id, st := range s.msgs {
		c := *st
		was.msgs[id] = &c
	}
	was.parts = make(map[partKey]int, len(s.parts))
	for k, v := range s.parts {
		was.parts[k] = v
	}
	return func() { *s = was }
}

type msgRow struct {
	id, typ          string
	seq, created, up int64
	data             string
}

// Read implements transcript.Source. A text part is written whole when its
// message completes and holds nothing before, so text goes out once, with
// the message; a tool call goes out when it is made and again with its
// result.
func (s *source) Read(onReset func(), fn func(line []byte) error) error {
	var out []record
	undo := s.keep()
	restarted := false
	err := s.st.query(func(ctx context.Context, db *sql.DB) error {
		var count int64
		var busy, idle int64
		if err := db.QueryRowContext(ctx, `select (select count(*) from session_message where session_id = ?1), coalesce(time_busy,0), coalesce(time_idle,0) from session_v2 where id = ?1`, s.id).Scan(&count, &busy, &idle); err != nil {
			return err
		}
		if count < s.count {
			// Messages that were delivered are gone (a revert, a
			// compaction): everything is delivered again.
			s.reset()
			restarted = true
			if onReset != nil {
				onReset()
			}
		}
		s.count = count

		var rows []msgRow
		var q *sql.Rows
		var err error
		if s.tail && !s.begun {
			q, err = db.QueryContext(ctx, `select id, type, seq, time_created, time_updated, data from session_message where session_id = ? order by seq desc limit ?`, s.id, tailMessages)
		} else {
			q, err = db.QueryContext(ctx, `select id, type, seq, time_created, time_updated, data from session_message where session_id = ? and time_updated >= ? order by seq`, s.id, s.cursor-cursorSlack)
		}
		if err != nil {
			return err
		}
		for q.Next() {
			var m msgRow
			if err := q.Scan(&m.id, &m.typ, &m.seq, &m.created, &m.up, &m.data); err == nil {
				rows = append(rows, m)
			}
		}
		// A read cut short (the deadline, a busy database) is no read: half
		// of the messages must not pass for all of them.
		if err := q.Err(); err != nil {
			q.Close()
			return err
		}
		if err := q.Close(); err != nil {
			return err
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].seq < rows[j].seq })
		if s.tail && !s.begun && len(rows) > 0 {
			// What lies before the window is the past: it is known and
			// never delivered, whenever it was written.
			old, err := db.QueryContext(ctx, `select id, type, seq from session_message where session_id = ? and seq < ?`, s.id, rows[0].seq)
			if err != nil {
				return err
			}
			for old.Next() {
				var id, typ string
				var seq int64
				if err := old.Scan(&id, &typ, &seq); err == nil {
					s.msgs[id] = &msgState{seq: seq, typ: typ, sent: true, sentDone: true, done: true}
				}
			}
			if err := old.Err(); err != nil {
				old.Close()
				return err
			}
			if err := old.Close(); err != nil {
				return err
			}
			var latest int64
			if err := db.QueryRowContext(ctx, `select coalesce(max(time_updated),0) from session_message where session_id = ?`, s.id).Scan(&latest); err == nil && latest > s.cursor {
				s.cursor = latest
			}
		}

		// Assistant messages that were not complete at the last read are
		// looked at again whether or not their row changed: a part of
		// theirs may have.
		inRows := map[string]bool{}
		for _, m := range rows {
			inRows[m.id] = true
		}
		var open []string
		for id, st := range s.msgs {
			if st.typ == "assistant" && !st.done && !inRows[id] {
				open = append(open, id)
			}
		}
		sort.Slice(open, func(i, j int) bool { return s.msgs[open[i]].seq < s.msgs[open[j]].seq })
		for _, id := range open {
			recs, err := s.partsOf(ctx, db, id, s.msgs[id])
			if err != nil {
				return err
			}
			out = append(out, recs...)
		}

		for _, m := range rows {
			if m.up > s.cursor {
				s.cursor = m.up
			}
			st := s.msgs[m.id]
			if st == nil {
				st = &msgState{seq: m.seq, typ: m.typ}
				s.msgs[m.id] = st
			}
			var d msgData
			_ = json.Unmarshal([]byte(m.data), &d)
			if m.typ != "assistant" {
				if !st.sent {
					st.sent, st.done = true, true
					out = append(out, record{K: "msg", ID: m.id, Type: m.typ, TS: m.created, Final: true, Data: json.RawMessage(m.data)})
				}
				continue
			}
			if st.sentDone {
				// Complete and delivered: read again only because of the
				// slack, and nothing in it changes any more.
				continue
			}
			st.model = d.Model.name()
			st.done = d.Time.Completed > 0 || d.Finish != ""
			if !st.sent {
				st.sent = true
				out = append(out, record{K: "msg", ID: m.id, Type: m.typ, TS: m.created, Model: st.model, Data: json.RawMessage(m.data)})
			}
			recs, err := s.partsOf(ctx, db, m.id, st)
			if err != nil {
				return err
			}
			out = append(out, recs...)
			if st.done && !st.sentDone {
				st.sentDone = true
				ts := d.Time.Completed
				if ts == 0 {
					ts = m.up
				}
				out = append(out, record{K: "msg", ID: m.id, Type: m.typ, TS: ts, Final: true, Model: st.model, Data: json.RawMessage(m.data)})
			}
		}

		// What the session row says the session is doing goes out when no
		// message said so: a source that began in the middle of a turn.
		if !s.begun {
			said := false
			for _, r := range out {
				if r.K == "msg" && (r.Type == "user" || r.Type == "idle" || r.Type == "assistant") {
					said = true
				}
			}
			if !said {
				status := transcript.StatusIdle
				if busy > 0 && busy > idle {
					status = transcript.StatusBusy
				}
				out = append(out, record{K: "status", Status: status, TS: max(busy, idle)})
			}
		}
		s.begun = true
		return nil
	})
	if err != nil {
		// Nothing of this read is delivered. After a restart the reader
		// was already told to start over, so the source starts over too.
		if restarted {
			s.reset()
		} else {
			undo()
		}
		return err
	}
	for _, r := range out {
		b, err := json.Marshal(r)
		if err != nil {
			continue
		}
		if err := fn(b); err != nil {
			return err
		}
	}
	return nil
}

// partsOf returns what is new in the parts of one assistant message.
func (s *source) partsOf(ctx context.Context, db *sql.DB, msgID string, st *msgState) ([]record, error) {
	q, err := db.QueryContext(ctx, `select ordinal, type, coalesce(call_id,''), time_created, time_updated, data from session_part where message_id = ? order by ordinal`, msgID)
	if err != nil {
		return nil, err
	}
	defer q.Close()
	var out []record
	for q.Next() {
		var ord int
		var typ, call, data string
		var created, up int64
		if err := q.Scan(&ord, &typ, &call, &created, &up, &data); err != nil {
			continue
		}
		key := partKey{msgID, ord}
		sent := s.parts[key]
		if sent == partFinal {
			continue
		}
		var d partData
		_ = json.Unmarshal([]byte(data), &d)
		rec := record{K: "part", ID: msgID, Type: typ, Ord: ord, Call: call, TS: created, Model: st.model, Data: json.RawMessage(data)}
		switch typ {
		case "tool":
			final := d.State.Status == "completed" || d.State.Status == "error"
			if sent < partCalled && len(d.State.Input) > 0 {
				s.parts[key] = partCalled
				out = append(out, rec)
			}
			if final {
				if s.parts[key] < partCalled {
					// Called and finished between two reads, with no
					// input recorded: the call still comes first.
					out = append(out, rec)
				}
				s.parts[key] = partFinal
				rec.Final, rec.TS = true, up
				out = append(out, rec)
			}
		case "reasoning":
			if d.Text != "" && (d.Time.Completed > 0 || st.done) {
				s.parts[key] = partFinal
				rec.Final = true
				out = append(out, rec)
			}
		default:
			// Text, and any kind of part this version does not know: out
			// once the message is complete.
			if st.done {
				s.parts[key] = partFinal
				rec.Final, rec.TS = true, up
				out = append(out, rec)
			}
		}
	}
	return out, q.Err()
}
