package wire

import (
	"bytes"
	"encoding/json"
	"math/rand/v2"
	"os"
	"strconv"
	"testing"
)

func publicCorpus(t testing.TB) [][]byte {
	read := func(name string, dst any) {
		p, err := os.ReadFile("../../contracts/v1/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(p, dst); err != nil {
			t.Fatal(err)
		}
	}
	var vectors []struct{ Input, Canonical string }
	var demo struct {
		Frames []struct{ Request, Response json.RawMessage }
	}
	read("vectors.json", &vectors)
	read("fixtures/demo.json", &demo)
	var all [][]byte
	for _, v := range vectors {
		all = append(all, []byte(v.Input), []byte(v.Canonical))
	}
	for _, frame := range demo.Frames {
		all = append(all, frame.Request, frame.Response)
	}
	if len(all) == 0 || len(demo.Frames) == 0 {
		t.Fatal("missing public seeds")
	}
	for _, s := range rawEdges {
		all = append(all, []byte(s))
	}
	return all
}

func tapes(t testing.TB) [][]byte {
	if CanonTapeSeeds == nil {
		return nil
	}
	return CanonTapeSeeds(t)
}

func mutate(r *rand.Rand, src []byte) []byte {
	i := r.IntN(len(src) + 1)
	j := i + r.IntN(len(src)-i+1)
	p := bytes.Clone(src)
	switch r.IntN(10) {
	case 0:
		return p[:i]
	case 1:
		return append(p[:i], p[j:]...)
	case 2:
		return append(p, byte(r.Uint32()))
	case 3:
		return append(append(p[:i], src[i:j]...), src[i:]...)
	case 4:
		return append(append(p[:i], rawEdges[r.IntN(len(rawEdges))]...), src[j:]...)
	case 5:
		return append(append(p[:i], byte(r.Uint32())), src[i:]...)
	case 6:
		return append(append([]byte("["), src...), ']')
	case 7:
		return append(append([]byte(`{"x":`), src...), `,"x":0}`...)
	default:
		if i < len(p) {
			p[i] ^= 1 << r.IntN(8)
		}
		return p
	}
}

func TestCanonDifferential(t *testing.T) {
	pub, private := publicCorpus(t), tapes(t)
	t.Logf("%d cases from %d, %d public seeds, %d in-memory tape seeds", *canonCases, *canonStart, len(pub), len(private))
	if *canonCases < 1 || *canonStart < 0 {
		t.Fatal("invalid case range")
	}
	for worker := range 4 {
		t.Run(strconv.Itoa(worker), func(t *testing.T) {
			t.Parallel()
			for j := worker; j < *canonCases; j += 4 {
				n := *canonStart + j
				r := rand.New(rand.NewPCG(uint64(n), 0xca1101))
				if n%4 != 0 {
					checkGo(t, n, randomGo(r), r.IntN(16) == 0)
					continue
				}
				corpus := pub
				if len(private) > 0 && n%1024 == 0 {
					corpus = private
				}
				p := mutate(r, corpus[r.IntN(len(corpus))])
				if r.IntN(2) == 0 {
					checkRaw(t, n, p)
				} else {
					checkGo(t, n, json.RawMessage(p), r.IntN(32) == 0)
				}
			}
		})
	}
}

// Only a selector and mutation seed are handed to Go's fuzzer for tape
// captures. It can persist or minimize those without writing title bytes.
func fuzzSeeds(f *testing.F) [][]byte {
	for i, p := range publicCorpus(f) {
		f.Add(uint64(i), uint16(0), p)
	}
	private := tapes(f)
	for i := range private {
		f.Add(uint64(i), uint16(i+1), []byte{})
	}
	return private
}

func fuzzInput(private [][]byte, seed uint64, idx uint16, p []byte) []byte {
	if idx == 0 || len(private) == 0 {
		return p
	}
	src := private[(int(idx)-1)%len(private)]
	if seed == uint64(idx-1) {
		return src
	}
	return mutate(rand.New(rand.NewPCG(seed, uint64(idx))), src)
}

func FuzzCanonical(f *testing.F) {
	private := fuzzSeeds(f)
	f.Fuzz(func(t *testing.T, seed uint64, idx uint16, p []byte) {
		p = fuzzInput(private, seed, idx, p)
		r := rand.New(rand.NewPCG(seed, uint64(idx)))
		checkGo(t, int(seed), randomGo(r), true)
		checkGo(t, int(seed), json.RawMessage(p), true)
		checkGo(t, int(seed), json.Number(p), false)
		checkGo(t, int(seed), synthetic{Any: string(p), Zero: []int{}}, false)
	})
}

func FuzzCanonicalJSON(f *testing.F) {
	private := fuzzSeeds(f)
	f.Fuzz(func(t *testing.T, seed uint64, idx uint16, p []byte) {
		checkRaw(t, int(seed), fuzzInput(private, seed, idx, p))
	})
}
