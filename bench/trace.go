package bench

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"bge.invalid/engine/bench/phase"
	"bge.invalid/engine/kernel/wire"
)

// A single continuous call. Parent spawn and LF bracket a child's
// monotonic offsets, with one shared wall-clock origin on the same host.
func (a Series) trace() {
	require(a.Operation != "" && a.Out != "", "trace needs -op and output")
	f := inspect(a.Fixture)
	var packet []byte
	if a.Operation == "new" {
		require(f.depth == 0, "new requires a setup-only source")
		var first struct{ Request json.RawMessage }
		check(json.Unmarshal(read(filepath.Join(f.match, "rules.jsonl")), &first))
		packet = first.Request
	} else {
		packet = read(filepath.Join(f.root, a.Operation+".json"))
	}
	q, e := wire.DecodeRequest(packet)
	check(e)
	rows := [][]string{{"fixture", "op", "side", "pin", "binary", "journal", "seq", "phase", "ns"}}
	var ref []byte
	for i, sub := range a.Subjects {
		exe, e := filepath.Abs(sub.Exe)
		check(e)
		parent := ""
		if a.RAM {
			parent = "/dev/shm"
		}
		tmp, e := os.MkdirTemp(parent, "waterfall-")
		check(e)
		defer os.RemoveAll(tmp)
		store := filepath.Join(tmp, "store")
		clean := a.CleanNext && i == 1 && q.Cmd != "new"
		if q.Cmd != "new" {
			var mem *os.File
			store, mem = f.copyStore(tmp, true, a.RAM)
			if mem != nil {
				defer mem.Close()
			}
			if clean {
				measure(f, tmp, store, exe, "cached", wire.Request{V: 1, Cmd: "view", Match: q.Match, Seat: q.Seat}, false)
				check(os.Remove(filepath.Join(tmp, "phases.json")))
			}
		}
		s := launch(exe, tmp, "cold", store, "", q)
		if i == 0 {
			ref = s.Reply
		}
		equal(ref, s.Reply)
		var obs observation
		check(json.Unmarshal(read(filepath.Join(tmp, "bge-cache-report.json")), &obs))
		if q.Cmd == "new" {
			require(obs.AppendSyncs == 1 && obs.OpenSyncs == 1 && obs.Replayed == 0, "not a fresh store")
		} else if clean {
			require(obs.clean(q.IsWrite(), f.depth), "trace clean miss")
		} else {
			require(obs.valid(true, q.IsWrite(), f.depth), "trace cache miss")
		}
		var events []phase.Mark
		check(json.Unmarshal(read(filepath.Join(tmp, "phases.json")), &events))
		require(len(events) > 0 && events[len(events)-1].Name == "reply", "missing reply clock")
		name, at := "start", s.Start
		sum := hash(exe)
		for j, m := range append(events, phase.Mark{At: s.Start + s.NS}) {
			require(m.At >= at, "clock changed during trace")
			rows = append(rows, []string{filepath.Base(f.root), a.Operation, []string{"base", "next"}[i], sub.Pin, sum, f.journal, strconv.Itoa(j), name, strconv.FormatInt(m.At-at, 10)})
			name, at = m.Name, m.At
		}
		fmt.Println(filepath.Base(f.root), a.Operation, sub.Pin, s.NS)
	}
	check(os.MkdirAll(a.Out, 0700))
	file, e := os.OpenFile(filepath.Join(a.Out, filepath.Base(f.root)+"-"+a.Operation+".csv"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	check(e)
	check(csv.NewWriter(file).WriteAll(rows))
	check(file.Close())
}
