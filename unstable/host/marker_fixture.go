//go:build bge_test

package host

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"

	"bge.invalid/engine/kernel/wire"
)

// TestMarkerContext is the closed WM inner object. Fixed arrays keep the
// factory argument independent of both the caller and the second branch.
type TestMarkerContext struct {
	Alternatives [3]struct {
		Token string `json:"token"`
		Value string `json:"value"`
	} `json:"alternatives"`
	Anchor    string `json:"anchor"`
	CaseID    string `json:"caseId"`
	Command   string `json:"command"`
	ItemID    string `json:"itemId"`
	Match     string `json:"match"`
	Owner     string `json:"owner"`
	Partition string `json:"partition"`
	Policy    string `json:"policy"`
	Scope     string `json:"scope"`
	V         int    `json:"v"`
}

type twinDescriptor struct {
	Authority     string               `json:"authority"`
	CaseID        string               `json:"caseId"`
	FixtureDigest string               `json:"fixtureDigest"`
	Fixtures      [2]TestMarkerContext `json:"fixtures"`
	Observer      string               `json:"observer"`
	Policy        string               `json:"policy"`
	Prefix        json.RawMessage      `json:"prefix"`
	PrefixDigest  string               `json:"prefixDigest"`
	Stores        struct {
		Control  string `json:"control"`
		Original string `json:"original"`
		Sample   string `json:"sample"`
	} `json:"stores"`
	V int `json:"v"`
}

type twinSource struct {
	match, caseID, anchor, owner, partition, itemID, command string
	values                                                   [3]string
	prefix, sample                                           string
}

// 63c04bc, bench/golden/wr/lab_{draft_isolation,rank_pay_reveal}.json.
// Pin the WL prefix (including assertions and probes) and the anchor's
// sampleSeedHex as separate canon-v1 digests. No candidate input or output
// can expand this list.
func twinSources() [2]twinSource {
	return [2]twinSource{
		{"wr_lab_m01_draft", "wr_lab_draft_isolation", "resample_planning_after_ussr_bid",
			"USSR", "hidden_bid", "row1", "", [3]string{"0", "1", "2"},
			"sha256:e792f71a63b644cdc4fab9ba607b4da1fcd84149caae38cad9f189c381b9c182", "sha256:28e9e704b97c4c1bc24614598ec03a21c3491befa8c3a1e1d353b8335be3780f"},
		{"wr_lab_m03_flow", "wr_lab_rank_pay_reveal", "resample_post_bid_hidden_order",
			"JPN", "hidden_order", "row2", "65", [3]string{`"J3"`, `"J4"`, `"J5"`},
			"sha256:f49655058173b7be339985130bf1e9130afc64c80e649f944e314527792727df", "sha256:bbb9c57a62d79ba67769d3df888327c0fd98dbbf252f63771a55b56280272a10"},
	}
}

func lowerHex(value string, n int) bool {
	if len(value) != n || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func twinDigest(s string) bool {
	h, ok := strings.CutPrefix(s, "sha256:")
	return ok && lowerHex(h, 64)
}

func (d *twinDescriptor) validate() (int, bool) {
	pair, err := wire.Digest(d.Fixtures)
	if err != nil || pair != d.FixtureDigest || d.V != 1 || d.Observer != "GBR" ||
		!twinDigest(d.Authority) || !twinDigest(d.Policy) {
		return 0, false
	}
	prefix, err := wire.Digest(d.Prefix)
	if err != nil || prefix != d.PrefixDigest {
		return 0, false
	}
	selected := -1
	seen := make(map[string]bool)
	for i, s := range twinSources() {
		c := d.Fixtures[i]
		if c.V != 1 || c.Scope != "WR_LAB_ONLY" || c.Policy != d.Policy ||
			c.Match != s.match || c.CaseID != s.caseID || c.Anchor != s.anchor ||
			c.Owner != s.owner || c.Partition != s.partition || c.ItemID != s.itemID || c.Command != s.command {
			return 0, false
		}
		for k, a := range c.Alternatives {
			suffix, ok := strings.CutPrefix(a.Token, "CANARY_")
			if a.Value != s.values[k] || !ok || !lowerHex(suffix, 32) || seen[a.Token] {
				return 0, false
			}
			seen[a.Token] = true
		}
		if s.caseID == d.CaseID && s.prefix == prefix {
			selected = i
		}
	}
	return selected, selected >= 0
}

const twinRoot = "wr-twin-v1-"

func (d *twinDescriptor) branch(dir string) string {
	stores := d.Stores
	role := ""
	seen := make(map[string]bool)
	for name, id := range map[string]string{"control": stores.Control, "original": stores.Original, "sample": stores.Sample} {
		if !lowerHex(id, 32) || seen[id] {
			return ""
		}
		seen[id] = true
		if filepath.Base(dir) == twinRoot+name+"-"+id {
			role = name
		}
	}
	return role
}

// TestTwin has no exported fields. Only the verified source contributes
// setup entropy and the ordered successful writes. No mutable registry.
type TestTwin struct {
	dir, role, pin string
	context        TestMarkerContext
	seed           [32]byte
	sample         string
	writes         []string
}

// TestParseTwin requires an independently supplied plan pin on every call.
// Round-trip equality also rejects case-folded keys, duplicates, unknowns,
// omissions, noncanonical encodings and truncated/overlong fixed arrays.
func TestParseTwin(dir, pin string, raw []byte) (*TestTwin, error) {
	var d twinDescriptor
	if len(raw) > wire.MaxRequestBytes || json.Unmarshal(raw, &d) != nil {
		return nil, ErrStore
	}
	canonical, err := wire.Canonical(d)
	if err != nil || !bytes.Equal(raw, canonical) {
		return nil, ErrStore
	}
	actual, err := wire.Digest(d)
	if err != nil || actual != pin {
		return nil, ErrStore
	}
	i, ok := d.validate()
	role := d.branch(dir)
	if !ok || role == "" || !filepath.IsAbs(dir) || dir != filepath.Clean(dir) {
		return nil, ErrStore
	}
	t := &TestTwin{dir: dir, role: role, pin: pin, context: d.Fixtures[i], sample: twinSources()[i].sample}

	// Decode only the fields needed for write admission, after authenticating
	// the complete closed source object against the compiled public pin.
	var prefix struct {
		Setup struct {
			SeedHex string
			Config  wire.Config
		}
		Steps []struct {
			Op, Seat, CommandID string
			Action              *wire.Action
			OnClone             bool
			Expect              struct{ OK bool }
		}
	}
	if json.Unmarshal(d.Prefix, &prefix) != nil || !lowerHex(prefix.Setup.SeedHex, 64) {
		return nil, ErrStore
	}
	if _, err := hex.Decode(t.seed[:], []byte(prefix.Setup.SeedHex)); err != nil {
		return nil, ErrStore
	}
	for _, s := range prefix.Steps {
		r := wire.Request{V: 1, Cmd: s.Op, Seat: s.Seat, Match: t.context.Match, CommandID: s.CommandID, Action: s.Action}
		if !r.IsWrite() || s.OnClone || !s.Expect.OK {
			continue
		}
		if s.Op == "new" {
			r.Game = "WR"
			r.Config = &prefix.Setup.Config
		}
		h, err := wire.Digest(r)
		if err != nil {
			return nil, ErrStore
		}
		t.writes = append(t.writes, h)
	}
	if len(t.writes) == 0 {
		return nil, ErrStore
	}
	return t, nil
}

// Only basis is resolved dynamically by the normal prompt path. The engine
// verifies the actual basis on admission and replay.
func (t *TestTwin) matches(seq int64, r wire.Request) bool {
	if seq < 1 || seq > int64(len(t.writes)) {
		return false
	}
	r.Basis = ""
	h, err := wire.Digest(r)
	return err == nil && h == t.writes[seq-1]
}

func (t *TestTwin) sampleAt(observer string, seed [32]byte, seq int64) bool {
	h, err := wire.Digest(hex.EncodeToString(seed[:]))
	return err == nil && t.role == "sample" && observer == "GBR" && h == t.sample && seq == int64(len(t.writes))
}
