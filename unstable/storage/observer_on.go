//go:build bge_test

package storage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// TestKeepCaches preserves all files during a read-only clone probe.
// Replay-only sample and twin recovery must never save a derived branch.
func (s *Store) TestKeepCaches() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.skipCloseCache = true
}

// C4_CACHE_OBSERVER.md. Keep the closed object separate from selectors,
// store data and paths. H and the independent runner own process isolation.
type cacheReport struct {
	V                   int    `json:"v"`
	Verifier            string `json:"verifier"`
	IndexHit            bool   `json:"indexHit"`
	VerifiedPrefixSeq   int64  `json:"verifiedPrefixSeq"`
	VerifiedPrefixBytes int64  `json:"verifiedPrefixBytes"`
	FullLines           int64  `json:"fullLines"`
	RestoredSeq         int64  `json:"restoredSeq"`
	Replayed            int64  `json:"replayed"`
	OpenSyncs           int64  `json:"openSyncs"`
	AppendSyncs         int64  `json:"appendSyncs"`
	CheckpointSyncs     int64  `json:"checkpointSyncs"`
	IndexSyncs          int64  `json:"indexSyncs"`
}

type cacheObserver struct {
	report         cacheReport
	mode           string
	enabled, ready bool
}

func (o *cacheObserver) begin() {
	o.mode = os.Getenv("BGE_TEST_CACHE_MODE")
	switch o.mode {
	case "", "off", "stale", "wrong-pin":
		o.enabled = os.Getenv("BGE_TEST_CACHE_REPORT") == "1"
	default:
		// An invalid runner configuration cannot produce success evidence.
		o.mode = "off"
	}
}

func (o *cacheObserver) disabled() bool { return o.mode == "off" }
func (o *cacheObserver) wrongPin() bool { return o.mode == "wrong-pin" }
func (o *cacheObserver) expectedVersion() string {
	if o.mode == "stale" {
		return "stale\n"
	}
	return prefixVersion
}

func (o *cacheObserver) reused(seq, offset int64) {
	o.report.IndexHit = true
	o.report.VerifiedPrefixSeq = seq
	o.report.VerifiedPrefixBytes = offset
}

func (o *cacheObserver) checked(lines int)  { o.report.FullLines += int64(lines) }
func (o *cacheObserver) restored(seq int64) { o.report.RestoredSeq = seq }
func (o *cacheObserver) replayed()          { o.report.Replayed++ }
func (o *cacheObserver) openSync()          { o.report.OpenSyncs++ }
func (o *cacheObserver) appendSync()        { o.report.AppendSyncs++ }
func (o *cacheObserver) checkpointSync(ok bool) {
	if ok {
		o.report.CheckpointSyncs++
	}
}
func (o *cacheObserver) indexSync(ok bool) {
	if ok {
		o.report.IndexSyncs++
	}
}

// A failed Open uses Close for cleanup too. Arm only after recovery succeeds.
func (o *cacheObserver) opened() { o.ready = o.enabled }

func (o *cacheObserver) closed(store string) {
	if !o.ready {
		return
	}
	o.ready = false
	cwd, err := os.Getwd()
	if err != nil {
		return
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return
	}
	store, err = filepath.EvalSymlinks(store)
	if err != nil {
		return
	}
	if strings.EqualFold(filepath.VolumeName(cwd), filepath.VolumeName(store)) {
		rel, err := filepath.Rel(store, cwd)
		if err != nil || !(rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
			return // Never write a report in the store.
		}
	}
	o.report.V, o.report.Verifier = 1, verifierID
	b, err := json.Marshal(o.report)
	if err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(cwd, "bge-cache-report.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	// The runner rejects missing or partial evidence. Observation failure
	// must never change the result of the real store operation.
	_, _ = f.Write(b)
	_ = f.Close()
}
