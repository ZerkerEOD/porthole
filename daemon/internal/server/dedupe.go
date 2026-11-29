package server

import (
	"sync"
	"time"
)

// maxClientIDLen bounds the id a client may give a request.
const maxClientIDLen = 64

// appliedKeep is how long a carried-out request id is remembered. A retry
// follows a lost answer within seconds; a client does not reuse an id.
const appliedKeep = 10 * time.Minute

// applied remembers, per device, the client ids of requests that were
// already carried out, so a request retried after a lost answer is not
// carried out twice.
type applied struct {
	mu   sync.Mutex
	seen map[string]time.Time
}

func newApplied() *applied { return &applied{seen: map[string]time.Time{}} }

// claim records id for device and reports whether it was new.
func (a *applied) claim(device, id string, now time.Time) bool {
	k := device + "\x00" + id
	a.mu.Lock()
	defer a.mu.Unlock()
	if at, ok := a.seen[k]; ok && now.Sub(at) < appliedKeep {
		return false
	}
	if len(a.seen) >= 1024 {
		for old, at := range a.seen {
			if now.Sub(at) >= appliedKeep {
				delete(a.seen, old)
			}
		}
	}
	a.seen[k] = now
	return true
}

// release forgets id after the request failed, so it can be tried again.
func (a *applied) release(device, id string) {
	if id == "" {
		return
	}
	a.mu.Lock()
	delete(a.seen, device+"\x00"+id)
	a.mu.Unlock()
}
