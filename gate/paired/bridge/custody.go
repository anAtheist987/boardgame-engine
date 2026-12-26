package bridge

import (
	"os"
	"path/filepath"
)

// Match G1's protected owner-only root and its explicitly private or
// inherited children. Never accept another trustee, even a local group.
func AllowedACL(acl, sid string, dir, root bool) bool {
	if sid == "" || root && !dir {
		return false
	}
	flags := ""
	if dir {
		flags = "OICI"
	}
	base := "O:" + sid + "D:"
	end := ";FA;;;" + sid + ")"
	if acl == base+"P(A;"+flags+end {
		return true
	}
	return !root && (acl == base+"AI(A;"+flags+"ID"+end || acl == base+"(A;"+flags+"ID"+end)
}

// The local closed transfer has an exact layout. Failed attempts live in
// separate pending directories and are never part of this approved return.
func ClosedTransfer(dir string) bool {
	for _, sub := range []struct {
		dir   string
		count int
	}{{dir, 4}, {filepath.Join(dir, "out"), 2}} {
		if !PrivateChild(sub.dir, true) {
			return false
		}
		entries, err := os.ReadDir(sub.dir)
		if err != nil || len(entries) != sub.count {
			return false
		}
	}
	for _, rel := range []string{"commit", "log", "exit", "out/receipt", "out/run.tar"} {
		if !PrivateChild(filepath.Join(dir, rel), false) {
			return false
		}
	}
	return true
}

// Recheck every reservation before receiving and immediately before
// publication. The transfer may outlive a change to a parent ACL.
func ProtectedAttempts(job, dir string) bool {
	for Private(dir) {
		if job == dir {
			return true
		}
		if filepath.Base(dir) != "next" {
			return false
		}
		dir = filepath.Dir(dir)
	}
	return false
}
