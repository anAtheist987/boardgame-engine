//go:build bge_test

package host

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/storage"
)

// One immutable descriptor per disposable match. Its directory distinguishes
// an incomplete or missing descriptor from a match that was never sampled.
const anchorDir = ".sample-v1"
const anchorFile = "anchor.json"

type cloneAnchor struct {
	Match, Observer    string
	Seq                int64
	Original, Prefix   string
	Seed               [32]byte
	Effective, Witness string
}

type anchorFileData struct {
	Anchor   cloneAnchor
	Checksum string
}

func encodeAnchor(a cloneAnchor) ([]byte, error) {
	sum, err := wire.Digest(a)
	if err != nil {
		return nil, ErrStore
	}
	return json.Marshal(anchorFileData{a, sum})
}

func (m *match) loadAnchor() (*cloneAnchor, error) {
	dir := filepath.Join(m.dir, anchorDir)
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.IsDir() {
		return nil, ErrStore
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != anchorFile || !entries[0].Type().IsRegular() {
		return nil, ErrStore
	}
	f, err := os.Open(filepath.Join(dir, anchorFile))
	if err != nil {
		return nil, ErrStore
	}
	defer f.Close()
	const limit = 4096
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	var data anchorFileData
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &data) != nil {
		return nil, ErrStore
	}
	// Comparing the entire encoding also rejects duplicate/unknown fields,
	// noncanonical values and incorrect fixed-array lengths.
	a := data.Anchor
	expected, err := encodeAnchor(a)
	if err != nil || !bytes.Equal(raw, expected) || a.Match != m.id || !wire.ValidID(a.Observer) ||
		a.Seq < 1 || a.Seq > wire.MaxInt || a.Original == "" || a.Prefix == "" || a.Witness == "" {
		return nil, ErrStore
	}
	return &a, nil
}

// Build privately, sync, then publish by a single directory rename while
// holding the exclusive store and match locks. No existing sample is replaced.
func (m *match) installAnchor(a cloneAnchor) error {
	raw, err := encodeAnchor(a)
	if err != nil {
		return ErrStore
	}
	target := filepath.Join(m.dir, anchorDir)
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return ErrStore
	}
	temp, err := os.MkdirTemp(m.dir, ".pending-sample-")
	if err != nil {
		return ErrStore
	}
	file := filepath.Join(temp, anchorFile)
	defer os.Remove(temp)
	defer os.Remove(file)
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return ErrStore
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if f.Close() != nil || err != nil || os.Rename(temp, target) != nil {
		return ErrStore
	}
	return nil
}

// Advance only on successfully reduced records. S has already verified the
// complete journal chain, including denials that never enter engine replay.
type prefix struct {
	Seq    int64
	Digest string
}

func (p *prefix) advance(rec storage.Record) error {
	if rec.Step == nil || rec.Step.Seq != p.Seq+1 {
		return ErrStore
	}
	next, err := wire.Digest(struct {
		Prev   string
		Record storage.Record
	}{p.Digest, rec})
	if err != nil {
		return ErrStore
	}
	p.Seq, p.Digest = rec.Step.Seq, next
	return nil
}

func (m *match) openJournal(scratch *frontier) (*storage.Store, error) {
	a, err := m.loadAnchor()
	if err != nil {
		return nil, ErrStore
	}
	recovery := m.recovery(scratch)
	if m.hooks.twin != nil {
		recovery, err = m.twinRecovery(recovery, a)
		if err != nil {
			return nil, ErrStore
		}
	}
	if m.hooks.sampling {
		recovery.Restore = nil
	}
	if a == nil {
		log, err := storage.Open(m.dir, m.id, recovery)
		if err == nil && recovery.Restore == nil {
			log.TestKeepCaches()
		}
		return log, err
	}
	// A checkpoint might predate the sample, contain it, or jump over it.
	// Always verify the unmodified prefix from genesis on this clone.
	recovery.Restore = nil
	replay := recovery.Replay
	var through prefix
	applied := false
	recovery.Replay = func(rec storage.Record) error {
		if err := replay(rec); err != nil {
			return err
		}
		if applied {
			return nil
		}
		if through.advance(rec) != nil {
			return ErrStore
		}
		if through.Seq < a.Seq {
			return nil
		}
		if through.Digest != a.Prefix || rec.Step.StateHash != a.Original {
			return ErrStore
		}
		summary, effective, witness, err := m.applySample(scratch, a)
		if err != nil || !summary.WitnessedChange || effective != a.Effective || witness != a.Witness {
			return ErrStore
		}
		applied = true
		return nil
	}
	log, err := storage.Open(m.dir, m.id, recovery)
	if err != nil {
		return nil, err
	}
	log.TestKeepCaches()
	if !applied {
		log.Close()
		return nil, ErrStore
	}
	m.hooks.anchor = a
	return log, nil
}
