// Package evidence writes private, single-platform gate-v1 bundles.
// Only observations go here. Verdicts belong to an independent reader.
package evidence

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"

	"bge.invalid/engine/game"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/wire"
)

type Identity struct{ Binary, Tags, Source, Platform string }
type Plan struct {
	Format, Gate, Variant string
	Producer              Identity
	Pins                  game.Versions
	Configs               []string // canonical wire configurations
	Tapes                 []string // one digest per setup or "seeded"
	Seeds                 []uint64
	Limits                [2]int
	Partitions            []Partition
	Creators              map[int]string `json:",omitempty"` // only non-first seats, by setup
}
type Partition struct{ Owner, Label, Token string }
type Row struct {
	Kind              string
	Request, Reply    string `json:",omitempty"`
	Exit              int    `json:",omitempty"`
	Seq               int64  `json:",omitempty"`
	Seat, Label, A, B string `json:",omitempty"`
	Draws             int    `json:",omitempty"`
}

// FaultLabel uses the private gate-v1 row label on failed calls only.
// Never put the provider's text into Reply, Reason or Coverage. These
// fields are consumed by client comparisons or appear in judge output.
func FaultLabel(e exec.Engine, response wire.Response) string {
	if response.Reject != nil && response.Reject.Code == "PROVIDER_FAULT" {
		if f, ok := exec.LastFault(e); ok {
			b, _ := json.Marshal(f)
			return string(b)
		}
	}
	return ""
}

type Unit struct {
	Reason    string
	Decisions int
	Coverage  map[string]int
	Rows      []Row
}
type metadata struct {
	Plan, Previous, Binary string
	Index, Setup           int
	Seed                   uint64
	Reason                 string
	Decisions              int
	Coverage               map[string]int
}
type seal struct {
	Plan, Binary string
	Count        int
	Tail         string
}

func Hash(b []byte) string { d := sha256.Sum256(b); return hex.EncodeToString(d[:]) }
func Self() (Identity, error) {
	path, err := os.Executable()
	if err != nil {
		return Identity{}, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return Identity{}, err
	}
	id := Identity{Binary: Hash(b), Platform: runtime.GOOS + "/" + runtime.GOARCH}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			switch s.Key {
			case "-tags":
				id.Tags = s.Value
			case "vcs.revision":
				id.Source = s.Value
			case "vcs.modified":
				if s.Value == "true" {
					id.Source += "+modified"
				}
			}
		}
	}
	if id.Source == "" {
		id.Source = "build:" + id.Binary
	}
	return id, nil
}

type Writer struct {
	dir string
	p   Plan
	end seal
}

func Start(dir string, p Plan) (*Writer, error) {
	if p.Format != "gate-v1" || len(p.Seeds) == 0 || len(p.Configs) == 0 {
		return nil, errors.New("empty plan")
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return nil, err
	}
	if err := os.Mkdir(filepath.Join(dir, "units"), 0700); err != nil {
		return nil, err
	}
	body, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	body = append(body, '\n')
	h := Hash(body)
	if err = publish(dir, "plan.json", body); err != nil {
		return nil, err
	}
	if err = publish(dir, "plan.sha256", []byte(h)); err != nil {
		return nil, err
	}
	end := seal{Plan: h, Binary: p.Producer.Binary}
	genesis, _ := json.Marshal(end)
	end.Tail = Hash(genesis)
	return &Writer{dir, p, end}, nil
}
func (w *Writer) PlanHash() string { return w.end.Plan }

func (w *Writer) Append(u Unit) error {
	i := w.end.Count
	if i >= len(w.p.Seeds)*len(w.p.Configs) {
		return errors.New("unexpected unit")
	}
	m := metadata{w.end.Plan, w.end.Tail, w.end.Binary, i, i % len(w.p.Configs), w.p.Seeds[i/len(w.p.Configs)], u.Reason, u.Decisions, u.Coverage}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	if err := enc.Encode(m); err != nil {
		return err
	}
	for _, r := range u.Rows {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	h := Hash(buf.Bytes())
	if err := publish(w.dir, fmt.Sprintf("units/%08d.unit", i), append([]byte(h+"\n"), buf.Bytes()...)); err != nil {
		return err
	}
	w.end.Count++
	w.end.Tail = h
	return nil
}
func (w *Writer) Seal() error {
	if w.end.Count != len(w.p.Seeds)*len(w.p.Configs) {
		return errors.New("incomplete")
	}
	b, _ := json.Marshal(w.end)
	b = append(b, '\n')
	return publish(w.dir, "checkpoint", append([]byte(Hash(b)+"\n"), b...))
}
func publish(dir, name string, b []byte) error {
	dst := filepath.Join(dir, name)
	f, err := os.OpenFile(dst+".tmp", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(dst+".tmp", dst)
}
