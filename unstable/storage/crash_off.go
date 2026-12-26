//go:build !bge_test

package storage

// Empty methods compile away in production. There is no runtime selector.
type crashArm struct{}

func (crashArm) at(string)                           {}
func (crashArm) duringWrite(string, journal, []byte) {}

func (crashArm) beforeAppend(journal, []byte)     {}
func (crashArm) afterSync()                       {}
func (crashArm) beforeReplace()                   {}
func (crashArm) duringCacheWrite(journal, []byte) {}
func (crashArm) afterCacheReplace()               {}
