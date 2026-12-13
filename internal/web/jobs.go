package web

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// job tracks a background import so the browser can follow it over SSE.
type job struct {
	mu       sync.Mutex
	lines    []string
	done     bool
	failed   bool
	resultID string
	changed  chan struct{}
	finished time.Time
}

type jobs struct {
	mu   sync.Mutex
	byID map[string]*job
}

func newJobs() *jobs { return &jobs{byID: map[string]*job{}} }

func (js *jobs) create() (string, *job) {
	id := randomID(8)
	j := &job{changed: make(chan struct{})}
	js.mu.Lock()
	defer js.mu.Unlock()
	// Forget jobs nobody has looked at for a while.
	for k, old := range js.byID {
		old.mu.Lock()
		stale := old.done && time.Since(old.finished) > 30*time.Minute
		old.mu.Unlock()
		if stale {
			delete(js.byID, k)
		}
	}
	js.byID[id] = j
	return id, j
}

func (js *jobs) get(id string) *job {
	js.mu.Lock()
	defer js.mu.Unlock()
	return js.byID[id]
}

func (j *job) log(line string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.lines = append(j.lines, line)
	close(j.changed)
	j.changed = make(chan struct{})
}

func (j *job) finish(resultID string, failed bool, line string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.lines = append(j.lines, line)
	j.done, j.failed, j.resultID = true, failed, resultID
	j.finished = time.Now()
	close(j.changed)
	j.changed = make(chan struct{})
}

func (j *job) isDone() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.done
}

// snapshot returns lines from index from onward, plus completion state and a
// channel closed on the next change.
func (j *job) snapshot(from int) (lines []string, done, failed bool, resultID string, changed <-chan struct{}) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if from < len(j.lines) {
		lines = append(lines, j.lines[from:]...)
	}
	return lines, j.done, j.failed, j.resultID, j.changed
}

func randomID(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}
