//go:build storage_load

package storage

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

// Component probes only. The synthetic bytes exercise the byte verifier,
// not the typed decoder. Keep setup and all file creation outside the timers.
func BenchmarkPrefixParse(b *testing.B) {
	s := newStore("m1")
	step := &Step{Batches: map[string][]wire.VisibleEvent{"A": {{}}, "B": {{}}}}
	const count = 4096
	for i := range count {
		off := int64(i) << 14
		id := fmt.Sprintf("advance_%016d", i)
		s.extendPrefix(location{start: off, end: off + 1<<14,
			digest: digest([]byte("body-" + id)), requestDigest: digest([]byte(id))}, identity{"A", id}, step)
	}
	b.SetBytes(int64(len(s.prefix)))
	for b.Loop() {
		x := newStore("m1")
		if len(x.parsePrefix(string(s.prefix), count<<14, prefixVersion)) != count || x.events("B") != count {
			b.Fatal("index miss")
		}
	}
}

func BenchmarkPrefixRead(b *testing.B) {
	for _, layout := range []string{"uniform", "skew"} {
		b.Run(layout, func(b *testing.B) {
			var data []byte
			var lines []location
			for i := range 1024 {
				width := 16 << 10
				if layout == "skew" {
					width = 4 << 10
					if i >= 768 {
						width = 52 << 10
					}
				}
				body := bytes.Repeat([]byte{'x'}, width-1)
				start := int64(len(data))
				data = append(append(data, body...), '\n')
				lines = append(lines, location{start: start, end: int64(len(data)), digest: digest(body)})
			}
			f, err := os.CreateTemp(b.TempDir(), "prefix-*")
			if err != nil {
				b.Fatal(err)
			}
			defer f.Close()
			if _, err := f.Write(data); err != nil {
				b.Fatal(err)
			}
			for _, workers := range []int{1, 4} {
				b.Run(fmt.Sprintf("file-%d", workers), func(b *testing.B) {
					b.SetBytes(int64(len(data)))
					for b.Loop() {
						if !verifyPrefix(f, lines, workers) {
							b.Fatal("verification miss")
						}
					}
				})
			}
			b.Run("memory-4", func(b *testing.B) {
				r := bytes.NewReader(data)
				b.SetBytes(int64(len(data)))
				for b.Loop() {
					if !verifyPrefix(r, lines, 4) {
						b.Fatal("verification miss")
					}
				}
			})
			b.Run("bad-first", func(b *testing.B) {
				bad := append([]location(nil), lines...)
				bad[0].digest = digest(nil)
				for b.Loop() {
					if verifyPrefix(f, bad, 4) {
						b.Fatal("accepted damage")
					}
				}
			})
		})
	}
}

func BenchmarkCheckpointRead(b *testing.B) {
	s := newStore("m1")
	s.dir = b.TempDir()
	payload := bytes.Repeat([]byte{253, 255, 42}, 2147368)
	raw, err := encodeCheckpoint(checkpoint{Offset: 1, Prefix: digest(nil)}, payload)
	if err != nil {
		b.Fatal(err)
	}
	path := filepath.Join(s.dir, "checkpoint.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		b.Fatal(err)
	}
	b.Run("io", func(b *testing.B) {
		for b.Loop() {
			if got, err := os.ReadFile(path); err != nil || len(got) != len(raw) {
				b.Fatal("short read")
			}
		}
	})
	b.Run("decode", func(b *testing.B) {
		for b.Loop() {
			if p := decodeCheckpoint(raw); p == nil || len(p.payload) != len(payload) {
				b.Fatal("decode miss")
			}
		}
	})
	b.Run("file", func(b *testing.B) {
		for b.Loop() {
			if p := s.readCheckpoint(); p == nil || len(p.payload) != len(payload) {
				b.Fatal("checkpoint miss")
			}
		}
	})
}
