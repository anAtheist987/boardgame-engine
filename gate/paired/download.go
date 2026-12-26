package paired

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"bge.invalid/engine/gate/paired/bridge"
)

// A transfer is scoped to one attempt and both independently frozen peers.
// Only an acknowledged export can be polled again. It cannot launch units.
type download struct {
	Name, Return string
	Size         int64
}

func (r remoteSite) fetch(m Manifest, cache, target string, ret Return, size int64) error {
	return r.download(m, cache, target, ret, size, partSize)
}

func (r remoteSite) download(m Manifest, cache, target string, ret Return, size int64, width int) error {
	want, pin := ret.Linux, m.Linux.Revision
	if size <= 0 || width <= 0 || width > partSize || !bridge.HashRE.MatchString(want.Archive) || !bridge.Absent(target) {
		return refused
	}
	ticket := join(cache, "ticket")
	var d download
	if bridge.Absent(cache) {
		if os.Mkdir(cache, 0700) != nil || !bridge.PrivateChild(cache, true) {
			return refused
		}
		d = download{"pair-" + nonce()[:24], hash(ret), size}
		if err := r.begin(d.Name, pin, r.command(m, "export", want)); err != nil {
			return err
		}
		if bridge.WriteNew(ticket, bytesOf(d)) != nil {
			return refused
		}
	} else if !bridge.PrivateChild(cache, true) || !bridge.PrivateChild(ticket, false) || !bridge.Canonical(bridge.Small(ticket), &d) || d.Return != hash(ret) || d.Size != size {
		return refused
	}
	if s, err := r.wait(d.Name, pin); err != nil || s != hash(want) {
		return refused
	}

	// Each successful remote fetch atomically publishes a new directory.
	// A failed call (even after local rename) cannot populate the cache.
	get := func(file string) (string, error) {
		dir := join(cache, file)
		if !bridge.PrivateChild(cache, true) {
			return "", refused
		}
		if bridge.Absent(dir) {
			tmp, err := os.MkdirTemp(cache, "pending-")
			if err != nil || !bridge.PrivateChild(tmp, true) {
				return "", refused
			}
			recv := join(tmp, "received")
			if s, e := r.Call("fetch", d.Name, recv, "--file", file); e != nil || s != "" || !bridge.PrivateChild(tmp, true) || os.Rename(recv, dir) != nil {
				return "", refused
			}
			os.Remove(tmp) // now empty
		}
		if !validPartDir(dir, file, pin, want) {
			return "", refused
		}
		return join(dir, "out/"+file), nil
	}
	receipt, err := get("receipt")
	if err != nil || !bytes.Equal(bridge.Small(receipt), bytesOf(want)) {
		return refused
	}
	index, err := get("index")
	if err != nil {
		return refused
	}
	count := (size-1)/int64(width) + 1
	st, err := os.Lstat(index)
	if err != nil || st.Size() != count*sha256.Size {
		return refused
	}
	f, err := os.Open(index)
	if err != nil {
		return err
	}
	defer f.Close()
	var digest [sha256.Size]byte
	for i := 0; int64(i) < count; i++ {
		path, err := get(partName(i))
		if err != nil {
			return fmt.Errorf("part %d: %w", i, err)
		}
		st, err := os.Lstat(path)
		if err != nil || st.Size() < 1 || st.Size() > maxCompressed {
			return refused
		}
		if _, err = io.ReadFull(f, digest[:]); err != nil || bridge.ArchiveHash(path) != hex.EncodeToString(digest[:]) {
			return fmt.Errorf("part %d digest: %w", i, refused)
		}
	}

	// Allocate the raw Windows copy only after every network request succeeds.
	if os.Mkdir(target, 0700) != nil || !bridge.PrivateChild(target, true) || os.Mkdir(join(target, "out"), 0700) != nil {
		return refused
	}
	for _, name := range []string{"commit", "log", "exit", "out/receipt"} {
		if bridge.WriteNew(join(target, name), bridge.Small(join(join(cache, "receipt"), name))) != nil {
			return refused
		}
	}
	out, err := os.OpenFile(join(target, "out/run.tar"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = assemble(out, cache, size, width)
	if errors.Join(err, out.Sync(), out.Close()) != nil {
		return refused
	}
	return transfer(target, pin, want)
}

func validPartDir(dir, file, pin string, want Snapshot) bool {
	out := join(dir, "out")
	if !bridge.PrivateChild(dir, true) || !bridge.PrivateChild(out, true) {
		return false
	}
	entries, err := os.ReadDir(dir)
	files, e := os.ReadDir(out)
	if err != nil || e != nil || len(entries) != 4 || len(files) != 1 || files[0].Name() != file || !bridge.PrivateChild(join(out, file), false) {
		return false
	}
	for k, v := range map[string]string{"commit": pin, "log": hash(want), "exit": "0"} {
		p := join(dir, k)
		if !bridge.PrivateChild(p, false) || string(bridge.Small(p)) != v+"\n" {
			return false
		}
	}
	return true
}

func assemble(dst io.Writer, cache string, size int64, width int) error {
	for i := 0; size > 0; i++ {
		name := partName(i)
		dir := join(cache, name)
		n := min(size, int64(width))
		if !bridge.PrivateChild(dir, true) || !bridge.PrivateChild(join(dir, "out"), true) || expandPart(dst, join(dir, "out/"+name), n) != nil {
			return refused
		}
		size -= n
	}
	return nil
}
