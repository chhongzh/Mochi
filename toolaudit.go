package main

import (
	"sync"
	"time"
)

// toolAudit is the in-memory log of the tool calls an agent backend made,
// shown in the debug panel's Tool audit section. The Eino backend records
// every call through toolAuditMiddleware (eino.go): tool name, raw arguments,
// result or error, duration and whether it is still running. The tools reach
// the network on the user's behalf, so this is what lets the user see exactly
// what the model invoked. Only the newest toolAuditCap calls are kept.
const toolAuditCap = 64

type toolAuditEntry struct {
	ID       int
	Time     time.Time
	Name     string
	Args     string
	Result   string
	Err      string
	Duration time.Duration
	Running  bool
}

type toolAudit struct {
	mu      sync.Mutex
	entries []toolAuditEntry // oldest first
	nextID  int
}

func newToolAudit() *toolAudit { return &toolAudit{} }

// begin records a call that is about to run and returns its id.
func (a *toolAudit) begin(name, args string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.nextID++
	id := a.nextID
	a.entries = append(a.entries, toolAuditEntry{ID: id, Time: time.Now(), Name: name, Args: args, Running: true})
	if len(a.entries) > toolAuditCap {
		a.entries = append([]toolAuditEntry(nil), a.entries[len(a.entries)-toolAuditCap:]...)
	}
	return id
}

// finish completes the call with the given id with its result or error.
func (a *toolAudit) finish(id int, result string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := len(a.entries) - 1; i >= 0; i-- {
		e := &a.entries[i]
		if e.ID != id {
			continue
		}
		e.Running = false
		e.Result = result
		e.Duration = time.Since(e.Time)
		if err != nil {
			e.Err = err.Error()
		}
		break
	}
}

// snapshot returns the entries newest first.
func (a *toolAudit) snapshot() []toolAuditEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]toolAuditEntry, len(a.entries))
	for i := range a.entries {
		out[len(a.entries)-1-i] = a.entries[i]
	}
	return out
}

// counts returns how many calls are ok, failed and still running.
func (a *toolAudit) counts() (ok, failed, running int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range a.entries {
		switch {
		case e.Running:
			running++
		case e.Err != "":
			failed++
		default:
			ok++
		}
	}
	return
}

// clear drops every recorded call.
func (a *toolAudit) clear() {
	a.mu.Lock()
	a.entries = nil
	a.mu.Unlock()
}
