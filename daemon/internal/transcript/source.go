package transcript

import "os"

// Source delivers the records of one session's transcript, each once and
// oldest first. For most CLIs a record is a line of a JSONL file; a CLI that
// keeps its sessions elsewhere (a database) has a source of its own that
// hands its rows over as lines for the same parser.
type Source interface {
	// Read calls fn for every record that was not delivered before. When
	// what was delivered no longer holds (the file was truncated or replaced,
	// a row that was final changed), it calls onReset first and then delivers
	// everything again from the start. onReset may be nil.
	Read(onReset func(), fn func(line []byte) error) error
}

// NewFileSource follows a JSONL file. With tail above zero, a file longer
// than that is read from tail bytes before its end, without the line the cut
// falls in: enough for someone who only wants what the session is doing now.
// A file that does not exist yet is an error from Read until it does.
func NewFileSource(path string, tail int64) Source {
	return &fileSource{t: Tailer{Path: path}, tail: tail}
}

type fileSource struct {
	t     Tailer
	tail  int64
	begun bool
	// skip drops the next line: the first one after a cut into the file.
	skip bool
}

func (s *fileSource) Read(onReset func(), fn func(line []byte) error) error {
	if !s.begun {
		st, err := os.Stat(s.t.Path)
		if err != nil {
			return err
		}
		if s.tail > 0 && st.Size() > s.tail {
			s.t.Offset, s.skip = st.Size()-s.tail, true
		}
		s.begun = true
	}
	s.t.OnReset = func() {
		// The whole file is read again: nothing is cut any more.
		s.skip = false
		if onReset != nil {
			onReset()
		}
	}
	_, err := s.t.ReadAvailable(func(line []byte) error {
		if s.skip {
			s.skip = false
			return nil
		}
		return fn(line)
	})
	return err
}
