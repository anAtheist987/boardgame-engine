package storage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestCleanMarker(t *testing.T) {
	a, b, c, d := fixture(t)
	for _, name := range []string{"hit", "missing", "flip", "torn", "extra", "version", "match", "identity", "digest", "length", "behind", "ahead", "copied", "replaced", "edited", "suffix", "unwritable"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, hooks())
			appendTest(t, s, a, b, c)
			checkpointTest(t, s, "two")
			end := s.head.end
			closeTest(t, s)
			path := filepath.Join(dir, cleanFile)
			info, err := os.Stat(path)
			if err != nil || runtime.GOOS == "linux" && info.Mode().Perm()&0077 != 0 {
				t.Fatal("private marker missing")
			}
			old := readFile(t, dir, cleanFile)
			s = openTest(t, dir, hooks())
			if !s.marked {
				t.Fatal("did not skip barrier")
			}
			appendTest(t, s, d)
			closeTest(t, s)
			mark := readFile(t, dir, cleanFile)
			log := readFile(t, dir, "rules.jsonl")
			if bytes.Equal(mark, old) {
				t.Fatal("marker did not advance")
			}
			must := func(err error) {
				if err != nil {
					t.Fatal(err)
				}
			}
			journal := filepath.Join(dir, "rules.jsonl")
			switch name {
			case "missing", "unwritable":
				must(os.Remove(path))
				if name == "unwritable" {
					must(os.Mkdir(path, 0700))
				}
			case "flip":
				mark[len(mark)-3] ^= 1
				writeTest(t, dir, cleanFile, mark)
			case "torn":
				writeTest(t, dir, cleanFile, mark[:len(mark)/2])
			case "extra":
				writeTest(t, dir, cleanFile, append(mark, 'x'))
			case "match", "version", "identity", "length", "digest":
				// Recompute the checksum so only the binding can reject this case.
				fields := bytes.Fields(mark)
				i := map[string]int{"version": 1, "match": 2, "length": 3, "digest": 4, "identity": 5}[name]
				fields[i][len(fields[i])-1] ^= 1
				body := append(bytes.Join(fields[:6], []byte(" ")), '\n')
				writeTest(t, dir, cleanFile, append(body, digest(body)+"\n"...))
			case "behind":
				writeTest(t, dir, cleanFile, old)
			case "ahead":
				must(os.Truncate(journal, end))
			case "copied":
				dst := t.TempDir()
				for _, n := range []string{"rules.jsonl", "rules.idx", "checkpoint.json", cleanFile} {
					writeTest(t, dst, n, readFile(t, dir, n))
				}
				dir = dst
			case "replaced":
				must(os.Rename(journal, journal+".old"))
				writeTest(t, dir, "rules.jsonl", log)
			case "edited":
				log[42] ^= 1
				writeTest(t, dir, "rules.jsonl", log)
				// Preserve even the change-time binding. A hypothetical
				// shortcut checking only metadata and the last line
				// would now accept the altered interior.
				f, err := os.Open(journal)
				must(err)
				probe := newStore("m1")
				probe.log, probe.dir, probe.head = f, dir, s.head
				mark = probe.cleanBytes()
				writeTest(t, dir, cleanFile, mark)
				if !probe.cleanMatch() {
					t.Fatal("did not plant matching marker")
				}
				must(f.Close())
			case "suffix":
				writeTest(t, dir, "rules.jsonl", append(log, "uncommitted"...))
			}
			h := hooks()
			h.Restore = func(_, at Record, p []byte) error {
				if name == "edited" || at.Step.Seq != 2 || string(p) != "two" {
					t.Fatal("bad restore")
				}
				return nil
			}
			if name == "edited" {
				if got, err := Open(dir, "m1", h); got != nil || err != ErrStore {
					t.Fatal("accepted damaged journal")
				}
				if !bytes.Equal(mark, readFile(t, dir, cleanFile)) {
					t.Fatal("marked failed recovery")
				}
				return
			}
			s = openTest(t, dir, h)
			if s.marked != (name == "hit") {
				t.Fatal("wrong durability decision")
			}
			checkRetry(t, s, c)
			if name == "ahead" {
				appendTest(t, s, d)
			}
			checkRetry(t, s, d)
			closeTest(t, s)
			if !bytes.Equal(log, readFile(t, dir, "rules.jsonl")) {
				t.Fatal("marker changed journal")
			}
		})
	}
}

func TestCleanDirectoryBarriers(t *testing.T) {
	a, b, _, _ := fixture(t)
	for _, kind := range []string{"rename", "move", "copy"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			src := filepath.Join(root, "original")
			s := openTest(t, src, hooks())
			appendTest(t, s, a, b)
			checkpointTest(t, s, "two")
			closeTest(t, s)
			log := readFile(t, src, "rules.jsonl")
			marker := readFile(t, src, cleanFile)
			parent := root
			if kind != "rename" {
				parent = filepath.Join(root, "other")
				if err := os.Mkdir(parent, 0700); err != nil {
					t.Fatal(err)
				}
			}
			dst := filepath.Join(parent, "restored")
			if kind == "copy" {
				if err := os.Mkdir(dst, 0700); err != nil {
					t.Fatal(err)
				}
				for _, name := range []string{"rules.jsonl", prefixFile, "checkpoint.json", cleanFile} {
					writeTest(t, dst, name, readFile(t, src, name))
				}
			} else if err := os.Rename(src, dst); err != nil {
				t.Fatal(err)
			}

			// Exercise the real verification and join, failing only the new
			// parent. Inspect the poisoned store before Open would close it.
			h := hooks()
			x := newStore("m1")
			x.dir, x.checkPins = dst, h.CheckPins
			var err error
			x.lock, err = lock(filepath.Join(dst, "rules.lock"))
			if err != nil {
				t.Fatal(err)
			}
			defer x.Close()
			x.observer.begin()
			var dirs []string
			var fileSync bool
			err = x.recoverWithBarrier(h, func(f journal, dir string) error {
				fileSync = f != nil
				return openBarrier(f, dir, func(path string) error {
					dirs = append(dirs, path)
					if path == parent {
						return errors.New("parent sync")
					}
					return syncDir(path)
				})
			})
			hit := kind != "copy"
			if x.marked != hit || fileSync == hit || !slices.Equal(dirs, []string{dst, parent}) {
				t.Fatalf("marked=%t journal=%t dirs=%v", x.marked, fileSync, dirs)
			}
			if err != ErrStore || x.fault != ErrStore || x.Append(a) != ErrStore {
				t.Fatal("parent sync failure escaped")
			}
			closeTest(t, x)
			if !bytes.Equal(marker, readFile(t, dst, cleanFile)) {
				t.Fatal("failed recovery replaced marker")
			}
			s = openTest(t, dst, h)
			if s.marked != hit {
				t.Fatal("wrong journal sync decision on retry")
			}
			checkRetry(t, s, a)
			checkRetry(t, s, b)
			closeTest(t, s)
			if !bytes.Equal(log, readFile(t, dst, "rules.jsonl")) {
				t.Fatal("relocation changed journal")
			}
		})
	}
}

func TestBarrierJoinAndPoison(t *testing.T) {
	a, _, _, _ := fixture(t)
	for _, fault := range []string{"journal", "match", "parent", "success"} {
		t.Run(fault, func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, hooks())
			appendTest(t, s, a)
			started, replay := make(chan struct{}), make(chan struct{})
			h := hooks()
			h.Replay = func(Record) error { <-started; close(replay); return nil }
			calls := 0
			log := s.log
			if fault == "journal" {
				log = syncFailure{log}
			}
			err := s.rebuildWhileSyncing(h, nil, func() error {
				close(started)
				<-replay
				return openBarrier(log, dir, func(path string) error {
					calls++
					if path == dir && fault == "match" || path == filepath.Dir(dir) && fault == "parent" {
						return errors.New("directory sync")
					}
					return nil
				})
			})
			if calls != map[string]int{"journal": 0, "match": 1, "parent": 2, "success": 2}[fault] {
				t.Fatal("incomplete join")
			}
			if fault == "success" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err != ErrStore || s.Append(a) != ErrStore {
				t.Fatal("barrier failure escaped")
			}
			closeTest(t, s)
			if _, err := os.Stat(filepath.Join(dir, cleanFile)); !os.IsNotExist(err) {
				t.Fatal("marked failed barrier")
			}
		})
	}
}
