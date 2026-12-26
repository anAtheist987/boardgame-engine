// Package journal implements the v1 hash-framed Checkpoint and unit chain.
// Policy, setup reconstruction and prerequisite verification belong to callers.
package journal

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

var (
	ErrInvalid = errors.New("capture checkpoint invalid")
	ErrIO      = errors.New("capture checkpoint I/O failed")
)

type Checkpoint struct {
	Version, Plan, Run, OS, Arch, Host, CLI, GoVersion string
	Proof                                              string
	Count                                              int
	Tail                                               string
	Stream, Manifest                                   string
}

func Sum(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }

func (h Checkpoint) Genesis() string {
	h.Count, h.Tail, h.Manifest, h.Stream = 0, "", "", ""
	raw, _ := json.Marshal(h)
	return Sum(raw)
}

// File framing is hash LF compact metadata LF [exact JX segment].
// Re-encoding the typed header rejects extra, duplicate and omitted fields.
func Pack(v any, segment []byte) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, ErrInvalid
	}
	body := append(append(raw, '\n'), segment...)
	return append([]byte(Sum(body)+"\n"), body...), nil
}

func Unpack(raw []byte, v any) ([]byte, error) {
	hash, body, ok := bytes.Cut(raw, []byte("\n"))
	if !ok || len(hash) != 64 || string(hash) != Sum(body) {
		return nil, ErrInvalid
	}
	line, segment, ok := bytes.Cut(body, []byte("\n"))
	if !ok || json.Unmarshal(line, v) != nil {
		return nil, ErrInvalid
	}
	canonical, err := json.Marshal(v)
	if err != nil || !bytes.Equal(canonical, line) {
		return nil, ErrInvalid
	}
	return segment, nil
}

func SyncDirectory(dir string) error {
	// Windows does not expose directory fsync through os.File. The file
	// itself is always synced and closed before the same-volume rename.
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return ErrIO
	}
	defer d.Close()
	if d.Sync() != nil {
		return ErrIO
	}
	return nil
}

func Publish(root, path string, raw []byte) error {
	f, err := os.CreateTemp(root, ".jt-")
	if err != nil {
		return ErrIO
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err != nil || e != nil {
		return ErrIO
	}
	if os.Rename(f.Name(), path) != nil {
		return ErrIO
	}
	return SyncDirectory(filepath.Dir(path))
}

func StreamSum(f *os.File) (string, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", ErrIO
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", ErrIO
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func (h Checkpoint) Link(i int, previous, stored string, frame []byte) (string, error) {
	if len(frame) < 65 || stored != previous || i < 0 || i+1 == h.Count && string(frame[:64]) != h.Tail {
		return "", ErrInvalid
	}
	return string(frame[:64]), nil
}

// Advance publishes the next unit in a single-writer directory. A caller may
// recover one synced successor after checking its link and semantic evidence.
func (h *Checkpoint) Advance(root, path string, index int, frame []byte) error {
	if index != h.Count || len(frame) < 65 || frame[64] != '\n' || string(frame[:64]) != Sum(frame[65:]) || h.Manifest != "" {
		return ErrInvalid
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return ErrInvalid
	}
	if err := Publish(root, path, frame); err != nil {
		return err
	}
	h.Count++
	h.Tail = string(frame[:64])
	return nil
}
