//go:build !windows || !go1.25

package run

import "os"

// The Windows fallback on older toolchains uses publish's bounded retry.
func replacePrivate(src, dst string) error { return os.Rename(src, dst) }
