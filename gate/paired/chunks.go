package paired

import (
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	hashing "hash"
	"io"
	"os"

	"bge.invalid/engine/gate/paired/bridge"
)

// The raw byte count comes from the independent freeze, never the compressed
// data. It also fixes the part count and the exact length of the last part.
type measurement struct {
	Snapshot Snapshot
	Size     int64
}

type byteCount int64

func (n *byteCount) Write(p []byte) (int, error) {
	*n += byteCount(len(p))
	return len(p), nil
}

const (
	partSize      = 48 << 20
	maxCompressed = 64 << 20
)

func partName(i int) string { return fmt.Sprintf("part-%06d.gz", i) }

// Feed the original USTAR writer directly into independent gzip members.
// The index is just one SHA-256 per compressed member, in order.
type chunkWriter struct {
	dir        string
	size, used int
	file       *os.File
	gzip       *gzip.Writer
	digest     hashing.Hash
	index      []byte
}

func (w *chunkWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		if w.file == nil {
			f, err := os.OpenFile(join(w.dir, partName(len(w.index)/sha256.Size)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return written, err
			}
			w.file = f
			w.digest = sha256.New()
			dst := io.MultiWriter(f, w.digest)
			if w.gzip == nil {
				w.gzip, _ = gzip.NewWriterLevel(dst, gzip.BestSpeed)
			} else {
				w.gzip.Reset(dst)
			}
		}
		n, err := w.gzip.Write(p[:min(len(p), w.size-w.used)])
		written += n
		if err != nil {
			return written, err
		}
		w.used += n
		p = p[n:]
		if w.used == w.size {
			if err := w.finish(); err != nil {
				return written, err
			}
		}
	}
	return written, nil
}

func (w *chunkWriter) finish() error {
	if w.file == nil {
		return nil
	}
	err := errors.Join(w.gzip.Close(), w.file.Sync(), w.file.Close())
	w.file = nil
	w.used = 0
	if err == nil {
		w.index = w.digest.Sum(w.index)
	}
	return err
}

func exportParts(root, dir string, want Snapshot) error {
	if !bridge.PrivateChild(dir, true) {
		return refused
	}
	w := chunkWriter{dir: dir, size: partSize}
	got, err := freeze(root, &w)
	if w.finish() != nil || err != nil || got != want || len(w.index) == 0 || bridge.WriteNew(join(dir, "index"), w.index) != nil {
		return refused
	}
	return bridge.WriteNew(join(dir, "receipt"), bytesOf(got))
}

// Verify exactly one member including its CRC and footer. Do not write a
// single excess byte, accept concatenation, or drain a rejected expansion.
func expandPart(dst io.Writer, path string, size int64) error {
	st, err := os.Lstat(path)
	if err != nil || !bridge.PrivateChild(path, false) || st.Size() < 1 || st.Size() > maxCompressed || size < 1 || size > partSize {
		return refused
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	src := bufio.NewReader(io.LimitReader(f, maxCompressed+1))
	z, err := gzip.NewReader(src)
	if err != nil {
		return refused
	}
	defer z.Close()
	z.Multistream(false)
	if _, err = io.CopyN(dst, z, size); err != nil {
		return refused
	}
	var extra [1]byte
	if n, e := z.Read(extra[:]); n != 0 || e != io.EOF {
		return refused
	}
	if _, e := src.ReadByte(); e != io.EOF {
		return refused
	}
	return nil
}
