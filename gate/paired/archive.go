package paired

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/run"
	"bge.invalid/engine/gate/stream"
	"bge.invalid/engine/gate/trace"
	"bge.invalid/engine/gate/trace/journal"
)

const generation = "g000001/"
const maxMember = 256 << 20

// Freeze the native tree while the actual runner reservation is held.
// The persistent Windows lock stays at the original root.
func freeze(root string, dst io.Writer) (Snapshot, error) {
	var result Snapshot
	if !bridge.Private(root) {
		return result, refused
	}
	lock := join(root, "lock")
	if runtime.GOOS == "windows" {
		info, err := os.Lstat(lock)
		if err != nil || !bridge.PrivateChild(lock, false) || info.Size() != 0 {
			return result, refused
		}
	} else if !bridge.Absent(lock) {
		return result, refused
	}
	_, err := run.Observe(root, func(o run.Observation) error {
		h := sha256.New()
		tw := tar.NewWriter(io.MultiWriter(dst, h))
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if path == lock {
				return nil
			}
			if !bridge.PrivateChild(path, d.IsDir()) {
				return refused
			}
			name := "run/"
			if path != root {
				rel, e := filepath.Rel(root, path)
				if e != nil {
					return e
				}
				name += filepath.ToSlash(rel)
				if d.IsDir() {
					name += "/"
				}
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			hdr := &tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0600, Size: info.Size(), ModTime: info.ModTime(), Format: tar.FormatUSTAR}
			if d.IsDir() {
				hdr.Mode, hdr.Typeflag, hdr.Size = 0700, tar.TypeDir, 0
			}
			if err = tw.WriteHeader(hdr); err != nil || d.IsDir() {
				return err
			}
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = io.Copy(tw, f)
			return err
		})
		if err != nil || tw.Close() != nil {
			return refused
		}
		result = Snapshot{Native: o, Archive: fmt.Sprintf("%x", h.Sum(nil)), Terminal: bridge.ArchiveHash(join(root, generation+o.Token+".done"))}
		if !bridge.HashRE.MatchString(result.Terminal) {
			return refused
		}
		return nil
	})
	return result, err
}

func records(m Manifest, n Native, history []Snapshot) (map[string]string, error) {
	if len(history) == 0 {
		return nil, refused
	}
	p := m.schedule(n)
	digest, files := run.PinnedRecords(p, n.Runner, n.OS, n.Arch, []run.Input{p.Inputs[1], p.Inputs[0]})
	for i, s := range history {
		o := s.Native
		st := o.State
		if !st.Closed || st.Generation != 1 || st.Counter == 0 || st.PID < 1 || o.Birth == "" || len(o.Token) != 32 || strings.ContainsAny(o.Token, "/\\") ||
			!bridge.HashRE.MatchString(s.Archive) || !bridge.HashRE.MatchString(s.Terminal) ||
			o.Reserved.IsZero() || st.Wall.Before(o.Reserved) || o.End.Before(st.Wall) || o.End.Sub(st.Wall) > 20*time.Second ||
			i > 0 && (o.Reserved.Before(history[i-1].Native.End) || st.Completed < history[i-1].Native.State.Completed) ||
			st.Completed < 0 || st.Completed > len(p.Units) || o.Seal.Count != st.Completed || o.Seal.Plan != digest ||
			st.Status != run.Stopped && !(st.Status == run.Done && st.Completed == len(p.Units) && i == len(history)-1) {
			return nil, refused
		}
		for k, v := range o.Records(i == len(history)-1) {
			if _, ok := files[k]; ok || !bridge.HashRE.MatchString(v) {
				return nil, refused
			}
			files[k] = v
		}
		if files[generation+o.Token+".done"] != s.Terminal {
			return nil, refused
		}
	}
	if n.OS == "linux" && history[len(history)-1].Native.State.Completed > 0 {
		files[generation+"guard"] = "guard"
	}
	files[""] = "dir"
	files[generation] = "dir"
	return files, nil
}

func openStream(m Manifest, n Native, dst io.Writer) (*trace.Writer, stream.Manifest, error) {
	var p stream.Plan
	raw, err := m.tracePlan()
	if err != nil || bridge.Sum(raw) != m.Trace || !stream.Decode(raw, &p) {
		return nil, stream.Manifest{}, refused
	}
	meta := trace.Metadata{PlanSHA256: m.Trace, RunID: p.Run, Game: p.Game, WireGame: p.WireGame, GitCommit: p.Commit, GOOS: n.OS, GOARCH: n.Arch,
		SourceDigest: p.Source, CandidateDigest: p.Candidate, RulesDigest: p.Rules, ConfigDigest: p.Config, CanonVersion: p.Canon, RNGVersion: p.RNG,
		PolicyDigest: p.Policy.Digest, PolicySeedDigest: p.Policy.Seed, Seats: p.Seats, TestBuild: true}
	w, err := trace.New(dst, raw, meta, m.Scope)
	count := uint64(len(m.Plan.Seeds))
	return w, stream.Manifest{Format: "bge-r1-replay-manifest-v1", Game: p.Game, WireGame: p.WireGame, GitCommit: p.Commit, Arch: n.Arch, OS: n.OS, SeedCount: count, Denominators: stream.Coverage{Endpoints: count}}, err
}

// Inspect exact tar members without extraction. Validate the full chain,
// including every earlier stopped tail, separately from stream equality.
func inspect(m Manifest, n Native, history []Snapshot, path string, dst io.Writer) ([]byte, error) {
	return inspectUnits(m, n, history, path, dst, nil)
}
func inspectUnits(m Manifest, n Native, history []Snapshot, path string, dst io.Writer, units *[]string) ([]byte, error) {
	files, err := records(m, n, history)
	if err != nil || !bridge.PrivateChild(path, false) {
		return nil, refused
	}
	last := history[len(history)-1]
	w, manifest, err := openStream(m, n, dst)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	input := io.TeeReader(f, h)
	tr := tar.NewReader(input)
	i, j := 0, 0
	chain := last.Native.Seal.Plan
	tails := func() bool {
		for j < len(history) && history[j].Native.State.Completed == i {
			if history[j].Native.Seal.Chain != chain {
				return false
			}
			j++
		}
		return true
	}
	if !tails() {
		return nil, refused
	}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil || hdr.Uid != 0 || hdr.Gid != 0 || hdr.Linkname != "" || hdr.Format != tar.FormatUSTAR || !strings.HasPrefix(hdr.Name, "run/") {
			return nil, refused
		}
		name := strings.TrimPrefix(hdr.Name, "run/")
		expected, known := files[name]
		delete(files, name)
		if expected == "dir" {
			if hdr.Typeflag != tar.TypeDir || hdr.Size != 0 || hdr.Mode != 0700 {
				return nil, refused
			}
			continue
		}
		if hdr.Typeflag != tar.TypeReg || hdr.Mode != 0600 || hdr.Size < 0 || hdr.Size > maxMember {
			return nil, refused
		}
		raw, err := io.ReadAll(tr)
		if err != nil {
			return nil, refused
		}
		d := bridge.Sum(raw)
		if known {
			if expected == "guard" {
				var guard struct {
					PID   int
					Birth string
				}
				sum, b, ok := bytes.Cut(raw, []byte{'\n'})
				if !ok || bridge.Sum(b) != string(sum) || !bridge.Canonical(b, &guard) || guard.PID <= 0 || guard.Birth == "" {
					return nil, refused
				}
			} else if d != expected {
				return nil, refused
			}
			continue
		}
		if i >= last.Native.State.Completed || name != fmt.Sprintf("%s%08d.unit", generation, i) {
			return nil, refused
		}
		var sample stream.Terminal
		segment, err := journal.Unpack(raw, &sample)
		if err != nil || sample.Index != uint64(i) {
			return nil, refused
		}
		if len(m.Plan.Checks) > 0 {
			var proof string
			segment, proof, err = m.unpackAudit(i, segment)
			if err != nil {
				return nil, refused
			}
			if units != nil {
				*units = append(*units, hash([]any{sample, proof}))
			}
		}
		if err = w.ResumeUnit(segment); err != nil {
			return nil, err
		}
		if err = w.CheckTerminal(bytesOf(sample)); err != nil {
			return nil, err
		}
		manifest.Samples = append(manifest.Samples, sample)
		chain = hash([]string{chain, number(i), d})
		i++
		if !tails() {
			return nil, refused
		}
	}
	if rest, err := io.Copy(io.Discard, input); err != nil || rest != 0 || len(files) != 0 || j != len(history) || i != last.Native.State.Completed || fmt.Sprintf("%x", h.Sum(nil)) != last.Archive {
		return nil, refused
	}
	if last.Native.State.Status != run.Done {
		return nil, nil
	}
	raw := append(bytesOf(manifest), '\n')
	if err = w.Close(raw); err != nil {
		return nil, err
	}
	return raw, nil
}
