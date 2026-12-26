// Package bridge implements the v2 transport envelope and private custody.
// The caller supplies the site-specific command, framing tag and audit.
package bridge

import (
	"bge.invalid/engine/gate/run"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Request struct {
	Name, Pin, Plan string
	Width           int
	// Origin owns the native tree. Prior and Review identify the immediately
	// preceding stopped transport and the exact receipt cleared by the reviewer.
	Origin, Prior, Review string
}

var (
	NameRE = regexp.MustCompile(`^hp-[0-9a-f]{32}$`)
	PinRE  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	planRE = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./-]*\.json$`)
	HashRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

	Invalid = errors.New("refused")
)

func (r Request) Valid() bool {
	first := r.Name == r.Origin && r.Prior == "" && r.Review == ""
	next := NameRE.MatchString(r.Origin) && NameRE.MatchString(r.Prior) &&
		r.Name != r.Origin && r.Name != r.Prior && HashRE.MatchString(r.Review)
	return (first || next) && NameRE.MatchString(r.Name) && PinRE.MatchString(r.Pin) &&
		r.Width >= 1 && r.Width <= 72 && len(r.Plan) <= 240 &&
		planRE.MatchString(r.Plan) && path.Clean(r.Plan) == r.Plan
}

type Transport func(...string) (string, int)
type Protocol struct{ Tag string }
type Result struct{ Kind, Digest string }

func (p Protocol) Log(v Result) string { return p.Tag + " " + v.Kind + " " + v.Digest + "\n" }
func Sum(body []byte) string           { return fmt.Sprintf("%x", sha256.Sum256(body)) }

// Bridge records have a single canonical encoding. Reject repeated fields
// (including duplicate widths), unknown fields and case aliases.
func Canonical(body []byte, dst any) bool {
	if json.Unmarshal(body, dst) != nil {
		return false
	}
	b, err := json.Marshal(dst)
	return err == nil && bytes.Equal(body, b)
}

func Small(file string) []byte {
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 4096 {
		return nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	return b
}

func ArchiveHash(file string) string {
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return ""
	}
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Check the same evidence on receipt, before local clearance and again on
// the remote host before touching the original worker. Keep the inner tar opaque.
func (p Protocol) Evidence(dir, name, pin string, v Result) (Receipt, error) {
	if !ClosedTransfer(dir) {
		return Receipt{}, Invalid
	}
	return p.Envelope(dir, name, pin, v)
}

// The live remote attempt also holds the source, scheduler and process
// records. Its private out directory is distinct from the outer transport log.
func (p Protocol) Envelope(dir, name, pin string, v Result) (Receipt, error) {
	out := filepath.Join(dir, "out")
	body := Small(filepath.Join(out, "receipt"))
	var got Receipt
	if !Directory(dir) || !Directory(out) || !HashRE.MatchString(v.Digest) ||
		string(Small(filepath.Join(dir, "commit"))) != pin+"\n" ||
		string(Small(filepath.Join(dir, "exit"))) != "0\n" ||
		string(Small(filepath.Join(dir, "log"))) != p.Log(v) ||
		Sum(body) != v.Digest || !Canonical(body, &got) || !got.Valid() ||
		got.State.Status != v.Kind || got.Request.Name != name || got.Request.Pin != pin ||
		got.Archive != ArchiveHash(filepath.Join(out, "run.tar")) {
		return Receipt{}, Invalid
	}
	return got, nil
}

func (p Protocol) Receive(job, dir string, r Request, prev Receipt, v Result, call Transport) (Receipt, error) {
	dest := filepath.Join(job, "ready")
	if !ProtectedAttempts(job, dir) || !Absent(dest) || !Absent(filepath.Join(dir, "stopped")) || !HashRE.MatchString(v.Digest) {
		return Receipt{}, Invalid
	}
	if v.Kind == "stopped" {
		dest = filepath.Join(dir, "stopped")
	}
	stage, err := os.MkdirTemp(dir, "pending-")
	if err != nil {
		return Receipt{}, Invalid
	}
	if s, rc := call("fetch", r.Name, stage); rc != 0 || s != "" {
		return Receipt{}, Invalid
	}
	got, err := p.Evidence(stage, r.Name, r.Pin, v)
	if err != nil || got.Request != r || !got.Follows(prev) || !ProtectedAttempts(job, dir) || !Absent(dest) || !ClosedTransfer(stage) {
		return Receipt{}, Invalid
	}
	return got, os.Rename(stage, dest)
}

func Directory(dir string) bool {
	st, err := os.Lstat(dir)
	return err == nil && st.IsDir()
}

func Absent(path string) bool {
	_, err := os.Lstat(path)
	return os.IsNotExist(err)
}

func (r Request) Successor(name, digest string) Request {
	r.Prior, r.Name, r.Review = r.Name, name, digest
	return r
}

// Each next directory is an exclusive reservation. A missing launch ACK
// or any damage along this chain blocks further control of the job.
func (p Protocol) Current(dir, pin string) (string, Request, Receipt, error) {
	var prev Receipt
	var parent Request
	for Private(dir) {
		if !PrivateChild(filepath.Join(dir, "request"), false) || !PrivateChild(filepath.Join(dir, "started"), false) {
			return "", Request{}, Receipt{}, Invalid
		}
		body := Small(filepath.Join(dir, "request"))
		var r Request
		if !Canonical(body, &r) || !r.Valid() || r.Pin != pin ||
			string(Small(filepath.Join(dir, "started"))) != Sum(body) {
			break
		}
		if parent.Name == "" {
			if r.Prior != "" {
				break
			}
		} else {
			got, err := p.Evidence(filepath.Join(filepath.Dir(dir), "stopped"), parent.Name, pin, Result{"stopped", r.Review})
			if err != nil || got.Request != parent || !got.Follows(prev) || r != parent.Successor(r.Name, r.Review) {
				break
			}
			prev = got
		}
		next := filepath.Join(dir, "next")
		if Absent(next) {
			return dir, r, prev, nil
		}
		parent, dir = r, next
	}
	return "", Request{}, Receipt{}, Invalid
}

// Only consume the public CLI protocol. The runner owns all per-unit and process
// accounting, including checking the age of the terminal pulse at closure.
type State struct {
	Status                     string
	Generation, Completed, PID int
	Counter                    uint64
	Wall                       time.Time
	Closed                     bool
}

type Seal struct {
	Plan, Chain string
	Count       int
}

type StopResult struct{ Acknowledged, Closed bool }

type Receipt struct {
	Request                   Request
	State                     State
	Seal                      Seal
	Stop                      StopResult
	Units                     int
	Worker, PlanHash, Archive string
}

func (s State) Pulse() bool {
	return s.Generation == 1 && s.PID > 0 && s.Counter > 0 && !s.Wall.IsZero()
}

func (r Receipt) Valid() bool {
	if !r.Request.Valid() || !r.State.Pulse() || !r.State.Closed ||
		r.Units <= 0 || r.State.Completed < 0 || r.State.Completed > r.Units ||
		!HashRE.MatchString(r.Worker) || !HashRE.MatchString(r.PlanHash) || !HashRE.MatchString(r.Archive) {
		return false
	}
	if r.State.Status == "stopped" {
		return r.Stop.Acknowledged && r.Stop.Closed && r.Seal == (Seal{})
	}
	return r.State.Status == "done" && r.Stop == (StopResult{}) && r.State.Completed == r.Units &&
		r.Seal.Count == r.Units && HashRE.MatchString(r.Seal.Plan) && HashRE.MatchString(r.Seal.Chain)
}

func (r Receipt) Follows(prev Receipt) bool {
	if r.Request.Prior == "" {
		return prev == (Receipt{})
	}
	return prev.State.Status == "stopped" && r.Request == prev.Request.Successor(r.Request.Name, r.Request.Review) &&
		r.Worker == prev.Worker && r.PlanHash == prev.PlanHash && r.Units == prev.Units &&
		r.State.Completed >= prev.State.Completed && r.State.Wall.After(prev.State.Wall)
}

// The JSON decoder otherwise silently replaces or merges repeated Units
// and Env fields, including escaped and case-insensitive aliases.
func UniqueFields(d *json.Decoder) bool {
	t, err := d.Token()
	if err != nil {
		return false
	}
	if t != json.Delim('{') && t != json.Delim('[') {
		return true
	}
	seen := map[string]bool{}
	for d.More() {
		if t == json.Delim('{') {
			k, err := d.Token()
			key, ok := k.(string)
			key = strings.ToUpper(key)
			if err != nil || !ok || seen[key] {
				return false
			}
			seen[key] = true
		}
		if !UniqueFields(d) {
			return false
		}
	}
	_, err = d.Token()
	return err == nil
}

// Gaterun defaults unit environments to four threads regardless of the
// launcher's environment. Require the reviewed plan to pin each one.
func CheckWidth(plan []byte, width int) (int, error) {
	var p struct{ Units []struct{ Env []string } }
	if width < 1 || width > 72 || json.Unmarshal(plan, &p) != nil || len(p.Units) == 0 ||
		!UniqueFields(json.NewDecoder(bytes.NewReader(plan))) {
		return 0, Invalid
	}
	for _, unit := range p.Units {
		found := false
		for _, e := range unit.Env {
			key, _, _ := strings.Cut(e, "=")
			if strings.EqualFold(key, "GOMAXPROCS") {
				if found || e != "GOMAXPROCS="+strconv.Itoa(width) {
					return 0, Invalid
				}
				found = true
			}
		}
		if !found {
			return 0, Invalid
		}
	}
	return len(p.Units), nil
}

type Native func(args ...string) ([]byte, error)

func WaitClosed(cli Native, dir, plan, stop string, rec *Receipt, minimum int, poll time.Duration) error {
	var prev State
	b, err := cli("start", dir, plan)
	for err == nil {
		var s State
		if json.Unmarshal(b, &s) != nil || !s.Pulse() || s.Completed < minimum || s.Completed > rec.Units ||
			s.Counter < prev.Counter || s.Wall.Before(prev.Wall) || prev.PID != 0 && prev.PID != s.PID {
			break
		}
		if rec.Stop.Acknowledged {
			// G1 status on a closed stopped attempt checks the pinned plan,
			// prefix, token-bound stop and ack, diagnostics and terminal.
			if s.Status != "stopped" || !s.Closed {
				break
			}
			rec.State = s
			return nil
		}
		if s.Status == "done" && s.Closed && s.Completed == rec.Units {
			data, e := cli("verify", dir)
			var v Seal
			if e != nil || json.Unmarshal(data, &v) != nil || v.Count != rec.Units || !HashRE.MatchString(v.Plan) || !HashRE.MatchString(v.Chain) {
				break
			}
			rec.State, rec.Seal = s, v
			return nil
		}
		if age := time.Since(s.Wall); s.Status != "running" || s.Closed || age < 0 || age > 20*time.Second {
			break
		}
		prev, minimum = s, s.Completed
		if st, e := os.Lstat(stop); e == nil && st.IsDir() {
			data, e := cli("stop", dir, "30s")
			if e != nil || json.Unmarshal(data, &rec.Stop) != nil || !rec.Stop.Acknowledged || !rec.Stop.Closed {
				break
			}
		} else if !os.IsNotExist(e) {
			break
		} else {
			time.Sleep(poll)
		}
		b, err = cli("status", dir)
	}
	return Invalid
}

// Stable ordering permits a byte comparison of the entire closed native
// snapshot before resuming, without extracting the downloaded archive.
func Snapshot(root string, w io.Writer) error {
	cmd := run.Command(context.Background(), "tar", "--sort=name", "--format=gnu", "-cf", "-", "-C", root, "run")
	cmd.Stdout = w
	return cmd.Run()
}

func (p Protocol) Collect(r Request, runs string, data []byte, w io.Writer) error {
	job := filepath.Join(runs, r.Name)
	out := filepath.Join(job, "out")
	root := filepath.Join(runs, r.Origin, "native")
	plan := filepath.Join(root, "plan.json")
	dir := filepath.Join(root, "run")
	worker := filepath.Join(root, "gaterun")
	count, err := CheckWidth(data, r.Width)
	if err != nil || !Private(root) || !Private(out) {
		return Invalid
	}
	rec := Receipt{Request: r, Units: count, PlanHash: Sum(data), Worker: ArchiveHash(worker)}
	if rec.Worker == "" {
		return Invalid
	}
	cli := func(args ...string) ([]byte, error) {
		return run.Command(context.Background(), worker, args...).Output()
	}
	var prev Receipt
	if r.Prior == "" {
		if _, err := os.Lstat(dir); !os.IsNotExist(err) || WriteNew(plan, data) != nil {
			return Invalid
		}
	} else {
		prior := filepath.Join(runs, r.Prior)
		prev, err = p.Envelope(prior, r.Prior, r.Pin, Result{"stopped", r.Review})
		if err != nil || r != prev.Request.Successor(r.Name, r.Review) || !Private(dir) ||
			prev.Worker != rec.Worker || prev.PlanHash != rec.PlanHash || prev.Units != count ||
			ArchiveHash(plan) != rec.PlanHash {
			return Invalid
		}
		// Reserve one successor even if two submitters have the same receipt.
		// Preserve the reservation on any later uncertainty.
		if WriteNew(filepath.Join(prior, "successor"), []byte(r.Name)) != nil {
			return Invalid
		}
		b, e := cli("status", dir)
		var stopped State
		h := sha256.New()
		if e != nil || json.Unmarshal(b, &stopped) != nil || stopped != prev.State ||
			Snapshot(root, h) != nil || fmt.Sprintf("%x", h.Sum(nil)) != prev.Archive {
			return Invalid
		}
	}
	if WaitClosed(cli, dir, plan, filepath.Join(job, "stop"), &rec, prev.State.Completed, 5*time.Second) != nil ||
		!rec.Follows(prev) || ArchiveHash(worker) != rec.Worker || ArchiveHash(plan) != rec.PlanHash {
		return Invalid
	}
	archive := filepath.Join(out, "run.tar")
	f, err := os.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Invalid
	}
	err = Snapshot(root, f)
	if f.Close() != nil || err != nil {
		return Invalid
	}
	rec.Archive = ArchiveHash(archive)
	body, err := json.Marshal(rec)
	if err != nil || !rec.Valid() || WriteNew(filepath.Join(out, "receipt"), body) != nil {
		return Invalid
	}
	_, err = io.WriteString(w, p.Log(Result{rec.State.Status, Sum(body)}))
	return err
}

func WriteNew(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if f.Close() != nil {
		return Invalid
	}
	return err
}
