//go:build bge_test

package storage

import "os"

type crashArm struct{ point string }

// TestCrashAt arms a process exit on the next matching operation on s.
func (s *Store) TestCrashAt(point string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fault != nil {
		return s.fault
	}
	switch point {
	case "append", "synced", "checkpoint", "cache-write", "cache-replace", "before-append", "written", "marker-write", "marked", "head-write", "head-replace":
		s.crash.point = point
		return nil
	default:
		return ErrInvalid
	}
}

func (c crashArm) at(point string) {
	if c.point == point {
		os.Exit(86)
	}
}

func (c crashArm) duringWrite(point string, f journal, data []byte) {
	if c.point == point {
		part := data[:len(data)/2]
		if n, err := f.Write(part); err != nil || n != len(part) {
			os.Exit(87)
		}
		os.Exit(86)
	}
}

func (c crashArm) beforeAppend(log journal, packet []byte) {
	if c.point == "append" {
		part := packet[:len(packet)/2]
		if n, err := log.Write(part); err != nil || n != len(part) {
			os.Exit(87)
		}
		os.Exit(86)
	}
}

func (c crashArm) afterSync() {
	if c.point == "synced" {
		os.Exit(86)
	}
}

func (c crashArm) beforeReplace() {
	if c.point == "checkpoint" {
		os.Exit(86)
	}
}

func (c crashArm) duringCacheWrite(f journal, data []byte) {
	c.duringWrite("cache-write", f, data)
}

func (c crashArm) afterCacheReplace() {
	if c.point == "cache-replace" {
		os.Exit(86)
	}
}
