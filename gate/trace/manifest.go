package trace

import "maps"

type terminal struct {
	rows    int64
	head    Trace
	receipt string
}

type sample struct {
	Index      int               `json:"seedIndex"`
	SeedHex    string            `json:"seedHex"`
	Steps      int64             `json:"steps"`
	Seq        int64             `json:"seq"`
	RNGCounter int64             `json:"rngCounter"`
	StateHash  string            `json:"stateHash"`
	ViewHashes map[string]string `json:"viewHashes"`
	Receipt    string            `json:"terminalReceiptDigest"`
}

type manifest struct {
	Format       string `json:"format"`
	Game         string `json:"game"`
	WireGame     string `json:"wireGame"`
	GitCommit    string `json:"gitCommit"`
	GOOS         string `json:"goos"`
	GOARCH       string `json:"goarch"`
	SeedCount    int    `json:"seedCount"`
	Denominators struct {
		Endpoints int   `json:"endpointsReached"`
		Battles   int64 `json:"battleEndpoints"`
		Preview   int64 `json:"previewPrefixChecks"`
		Invalid   int64 `json:"invalidMutationRejects"`
		Retry     int64 `json:"staleRetryChecks"`
		Canary    int64 `json:"canaryChecks"`
		Resample  int64 `json:"resampleByteDiffChecks"`
		Replay    int64 `json:"replayDeterminismChecks"`
	} `json:"denominators"`
	Samples []sample `json:"samples"`
}

func (w *Writer) matchesEnd(i int, s sample) bool {
	end := w.ends[i]
	t := end.head
	return s.Index == w.offset+i && hex64.MatchString(s.SeedHex) && seedDigest(s.SeedHex) == w.plan.Seeds[i].Digest &&
		s.Seq == t.Seq && s.Steps == t.Seq-1 && s.RNGCounter == t.RNGCounter && s.StateHash == t.StateHash &&
		maps.Equal(s.ViewHashes, t.ViewHashes) && s.Receipt == end.receipt
}

// CheckTerminal binds one sample immediately after ResumeUnit, including
// for a stopped prefix that has no final manifest or footer yet.
func (w *Writer) CheckTerminal(raw []byte) error {
	i := len(w.ends) - 1
	var s sample
	if w.err != nil || w.closed || w.active != nil || i < 0 || !closed(raw, &s) || !w.matchesEnd(i, s) {
		return w.fail("terminal")
	}
	return nil
}

// Close binds the footer to the exact unmodified J file including any LF.
// The caller retains ownership of the underlying writer.
func (w *Writer) Close(raw []byte) error {
	if w.err != nil || w.closed || w.active != nil || len(w.ends) != len(w.plan.Seeds) {
		return w.fail("incomplete")
	}
	var m manifest
	if !closed(raw, &m) || m.Format != manifestFormat || m.Game != w.plan.Game ||
		m.WireGame != w.plan.WireGame || m.GitCommit != w.plan.GitCommit ||
		m.GOOS != w.os || m.GOARCH != w.plan.GOARCH || m.SeedCount != len(w.ends) ||
		m.Denominators.Endpoints != m.SeedCount || len(m.Samples) != m.SeedCount {
		w.err = failure(0, 0, "manifest")
		return w.err
	}
	d := m.Denominators
	if w.plan.Mode == "full" && min(d.Battles, d.Preview, d.Invalid, d.Retry, d.Canary, d.Resample, d.Replay) == 0 {
		w.err = failure(0, 0, "coverage")
		return w.err
	}
	for i, s := range m.Samples {
		if !w.matchesEnd(i, s) {
			w.err = failure(i, w.ends[i].rows, "terminal")
			return w.err
		}
	}
	w.closed = true
	return w.emit(object{"type": "footer", "seedCount": len(w.ends), "rowCount": w.total, "manifestSha256": fileHash(raw)})
}
