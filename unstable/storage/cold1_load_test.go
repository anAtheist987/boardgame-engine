//go:build storage_load

package storage

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"bge.invalid/engine/kernel/wire"
)

// Private disposable probes only. Never open an authority on the source.
// Print sizes and timings, never bytes, identifiers or paths.
func TestDuneRecordWidths(t *testing.T) {
	root := os.Getenv("COLD1_INPUT")
	if root == "" {
		t.Skip("needs paired synthetic fixtures")
	}
	paths, err := filepath.Glob(filepath.Join(root, "dune5000", "store", "match-*"))
	if err != nil || len(paths) != 1 {
		t.Fatal("need one match")
	}
	data := readFile(t, paths[0], "rules.jsonl")
	rows := bytes.Split(data, []byte{'\n'})
	if len(rows) != 5002 || len(rows[5001]) != 0 {
		t.Fatal("wrong depth")
	}
	sizes := map[string][]int{}
	add := func(k string, n int) { sizes[k] = append(sizes[k], n) }
	var prev map[string]json.RawMessage
	for i, b := range rows[:5001] {
		var row struct {
			Result json.RawMessage
			Step   struct{ Projections, Issued, Facts, Batches json.RawMessage }
		}
		if json.Unmarshal(b, &row) != nil {
			t.Fatal("line")
		}
		var seats map[string]json.RawMessage
		if json.Unmarshal(row.Step.Projections, &seats) != nil || len(seats) != 6 {
			t.Fatal("seat count")
		}
		if i > 0 {
			add("line", len(b)+1)
			add("result", len(row.Result))
			add("projections", len(row.Step.Projections))
			add("issued", len(row.Step.Issued))
			add("facts", len(row.Step.Facts))
			add("batches", len(row.Step.Batches))
			unchanged := 0
			for seat, v := range seats {
				if bytes.Equal(v, prev[seat]) {
					unchanged += len(v)
				}
			}
			add("unchanged-seat-bytes", unchanged)
		}
		prev = seats
	}
	for _, k := range slices.Sorted(maps.Keys(sizes)) {
		vs := sizes[k]
		total := 0
		for _, v := range vs {
			total += v
		}
		slices.Sort(vs)
		t.Logf("%s mean=%.1f P95=%d max=%d", k, float64(total)/float64(len(vs)), vs[4749], vs[4999])
	}
}

func TestColdComponents(t *testing.T) {
	root := os.Getenv("COLD1_INPUT")
	if root == "" {
		t.Skip("needs paired synthetic fixtures")
	}
	for _, title := range []string{"demo5000", "his5000", "dune5000"} {
		t.Run(title, func(t *testing.T) {
			dir := filepath.Join(root, title)
			q, err := wire.DecodeRequest(readFile(t, dir, "view.json"))
			if err != nil {
				t.Fatal("bad view")
			}
			matches, err := filepath.Glob(filepath.Join(dir, "store", "match-*"))
			if err != nil || len(matches) != 1 {
				t.Fatal("need one match")
			}
			dir = matches[0]
			index := readFile(t, dir, prefixFile)
			journal := readFile(t, dir, "rules.jsonl")
			cp := decodeCheckpoint(readFile(t, dir, "checkpoint.json"))
			if cp == nil || cp.IndexDigest != digest(index) {
				t.Fatal("incompatible caches")
			}
			scratch := newStore(q.Match)
			lines := scratch.parsePrefix(string(index), cp.Offset, prefixVersion)
			if len(lines) != 5000 || scratch.head.end != cp.Offset || scratch.head.digest != cp.Prefix {
				t.Fatal("wrong frontier")
			}
			t.Logf("bytes journal=%d prefix=%d index=%d", len(journal), cp.Offset, len(index))
			if title == "dune5000" {
				var row struct{ Step map[string]json.RawMessage }
				tail := journal[cp.Offset:]
				if json.Unmarshal(tail, &row) != nil {
					t.Fatal("invalid row")
				}
				t.Logf("last line bytes=%d", len(tail))
				for _, key := range []string{"projections", "issued", "batches", "facts", "random"} {
					t.Logf("%s=%d", key, len(row.Step[key]))
				}
			}
			f, err := os.Open(filepath.Join(dir, "rules.jsonl"))
			if err != nil {
				t.Fatal("open")
			}
			defer f.Close()
			must := func(err error) {
				if err != nil {
					t.Fatal(err)
				}
			}
			times := map[string][]int64{}
			record := func(key string, start time.Time) { times[key] = append(times[key], time.Since(start).Nanoseconds()) }
			n := 20
			if os.Getenv("COLD1_SHORT") == "1" {
				n = 3
			}
			for i := range n {
				start := time.Now()
				idx, err := os.Open(filepath.Join(dir, prefixFile))
				must(err)
				stat, err := idx.Stat()
				must(err)
				data := make([]byte, stat.Size())
				_, err = io.ReadFull(idx, data)
				must(err)
				must(idx.Close())
				if digest(data) != cp.IndexDigest {
					t.Fatal("index mismatch")
				}
				record("index", start)
				start = time.Now()
				if len(newStore(q.Match).parsePrefix(string(data), cp.Offset, prefixVersion)) != 5000 {
					t.Fatal("parse")
				}
				record("parse", start)
				for j := range 2 {
					var r io.ReaderAt = f
					key := "file"
					if (i+j)%2 == 1 {
						r = bytes.NewReader(journal)
						key = "memory"
					}
					start = time.Now()
					if !verifyPrefix(r, lines, 4) {
						t.Fatal("prefix mismatch")
					}
					record(key, start)
				}
			}
			// Same-sized writes on the measurement volume. No application store
			// is opened here. The temporary files are destroyed after this probe.
			tmp := t.TempDir()
			log, err := os.CreateTemp(tmp, "journal-*")
			must(err)
			defer log.Close()
			must(log.Sync())
			scratch.dir = tmp
			scratch.pins = cp.Pins
			scratch.prefix = index
			for i := range n {
				start := time.Now()
				must(log.Sync())
				record("clean-file", start)
				start = time.Now()
				must(syncDir(tmp))
				record("directory", start)
				start = time.Now()
				must(syncDir(filepath.Dir(tmp)))
				record("parent", start)
				_, err := log.Write(journal[cp.Offset:])
				must(err)
				start = time.Now()
				must(log.Sync())
				record("append", start)
				if i < 5 {
					for j := range 2 {
						durable := (i+j)%2 == 0
						key := "close-save"
						if durable {
							key = "synced-save"
						}
						start = time.Now()
						must(scratch.checkpoint(cp.payload, durable))
						record(key, start)
					}
				}
			}
			for _, key := range slices.Sorted(maps.Keys(times)) {
				v := times[key]
				slices.Sort(v)
				t.Logf("%s n=%d ms min/p50/p95 %.3f %.3f %.3f", key, len(v), float64(v[0])/1e6, float64(v[(len(v)-1)/2])/1e6, float64(v[(len(v)*95-1)/100])/1e6)
			}
		})
	}
}
