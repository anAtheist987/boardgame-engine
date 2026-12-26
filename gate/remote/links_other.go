//go:build !windows && !unix

package remote

import "os"

// Fail closed on platforms without link count support.
func singleLink(*os.File, os.FileInfo) bool { return false }
