package paired

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/run"
	"bge.invalid/engine/wire"
)

// Reviewer is the external trust boundary. Reserve must verify the proposed
// manifest against an independently frozen inventory and consume the sole
// successor. Review must independently check both originals, history,
// prerequisites and the complete title mutation inventory.
type Reviewer interface {
	Authority
	Review(Review) (Verdict, error)
}

type Review struct {
	Manifest Manifest
	Returns  []Return
	Receipt  string
}

type Verdict struct {
	Manifest, Receipt, Status string
	Mutations                 []Mutation
	Privacy                   []PrivacyReview `json:",omitempty"`
}

// PrivacyReview covers the full paired history for one observer and label.
// A rule actor may appear in a label, never in Observer.
type PrivacyReview struct {
	Setup                                     int
	Observer, Label, Status, Evidence, Reason string
}

func (m Manifest) reviewed(rows []PrivacyReview, proofs map[string]bool) bool {
	type key struct {
		i           int
		seat, label string
	}
	needed := map[key]bool{}
	for i, c := range m.Plan.Checks {
		if !c.Review {
			continue
		}
		var cfg wire.Config
		if i >= len(m.Setups) || json.Unmarshal([]byte(m.Setups[i]), &cfg) != nil {
			return false
		}
		for _, s := range cfg.Seats {
			needed[key{i, s, ""}] = true // positive change, not a blanket exemption
			for _, p := range c.Partitions {
				if p.Owner != s {
					needed[key{i, s, p.Label}] = true
				}
			}
			for _, label := range c.Disclosures {
				needed[key{i, s, label}] = true
			}
		}
	}
	for _, row := range rows {
		k := key{row.Setup, row.Observer, row.Label}
		if row.Label == "" || !needed[k] || !bridge.HashRE.MatchString(row.Evidence) || proofs[row.Evidence] {
			return false
		}
		proofs[row.Evidence] = true
		delete(needed, k)
		switch row.Status {
		case "witnessed":
			delete(needed, key{k.i, k.seat, ""})
		case "no-alternative":
			if strings.TrimSpace(row.Reason) == "" {
				return false
			}
		default:
			return false
		}
	}
	return len(needed) == 0
}

type Mutation struct {
	ID              string
	Privacy, Killed bool
	Evidence        string
}

var (
	errReviewer    = errors.New("install the independently pinned bgereview.exe beside the tagged bge executable")
	errReservation = errors.New("ask the independent reviewer to check the proposed window and its reservation before any retry")
	errIncomplete  = errors.New("fetch both closed native runs and complete the approved 10000-game schedule before judging")
	errVerdict     = errors.New("obtain an independent pass bound to this manifest and final receipt")
	errMutants     = errors.New("supply verified title mutation results with all privacy mutants killed and at least 90% killed overall")
)

// Only the trusted reviewer can supply a verdict. A self-reported file in
// the job directory, even one matching every digest, has no authority.
func (r Review) approve(reviewer Reviewer) (Verdict, error) {
	if reviewer == nil {
		return Verdict{}, errReviewer
	}
	manifest, receipt := hash(r.Manifest), r.Receipt
	private := r.Manifest.Plan.Game != "DEMO"
	v, err := reviewer.Review(r)
	if err != nil || v.Manifest != manifest || v.Receipt != receipt || v.Status != "pass" {
		return Verdict{}, errVerdict
	}
	seen := map[string]bool{}
	proofs := map[string]bool{}
	killed, privacy := 0, 0
	for _, m := range v.Mutations {
		if m.ID == "" || seen[m.ID] || !bridge.HashRE.MatchString(m.Evidence) || proofs[m.Evidence] {
			return Verdict{}, errMutants
		}
		seen[m.ID], proofs[m.Evidence] = true, true
		if m.Privacy {
			if !m.Killed {
				return Verdict{}, errMutants
			}
			privacy++
		}
		if m.Killed {
			killed++
		}
	}
	if len(seen) == 0 || private && privacy == 0 || killed*10 < 9*len(seen) {
		return Verdict{}, errMutants
	}
	if hash(r.Manifest) != manifest || !r.Manifest.reviewed(v.Privacy, proofs) {
		return Verdict{}, errors.New("provide independent disclosure evidence and justified exclusions for each setup, observer and hidden partition")
	}
	return v, nil
}

// The composition pins its independently provisioned relay at build time
// with -ldflags -X. Never accept executable paths or pins from a job.
var reviewerSHA256 string

type relay struct{ root, exe string }

func installedReviewer(root string) (Reviewer, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, errReviewer
	}
	r := relay{root, join(filepath.Dir(exe), "bgereview.exe")}
	if !r.valid() {
		return nil, errReviewer
	}
	return r, nil
}

func (r relay) valid() bool {
	return bridge.HashRE.MatchString(reviewerSHA256) && bridge.ArchiveHash(r.exe) == reviewerSHA256
}

func (r relay) call(op string, in, out any) error {
	if !r.valid() {
		return errReviewer
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := run.Command(ctx, r.exe, op, r.root)
	cmd.Stdin = bytes.NewReader(bytesOf(in))
	raw, err := cmd.Output()
	if err != nil || !r.valid() || !bridge.Canonical(bytes.TrimSuffix(raw, []byte{'\n'}), out) {
		return refused
	}
	return nil
}
func (r relay) Reserve(p Proposal) (Window, error) {
	var w Window
	err := r.call("reserve", p, &w)
	return w, err
}
func (r relay) Review(p Review) (Verdict, error) {
	var v Verdict
	err := r.call("review", p, &v)
	return v, err
}
