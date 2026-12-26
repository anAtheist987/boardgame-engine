//go:build history_load

package exec_test

import (
	"syscall"
	"time"
	"unsafe"
)

// time.Now can round short callbacks to zero on Windows. Use the
// monotonic performance counter for intervals only. No timer settings change.
func init() {
	dll := syscall.NewLazyDLL("kernel32.dll")
	read := func(proc *syscall.LazyProc) int64 {
		var n int64
		if ok, _, err := proc.Call(uintptr(unsafe.Pointer(&n))); ok == 0 {
			panic(err)
		}
		return n
	}
	freq := read(dll.NewProc("QueryPerformanceFrequency"))
	counter := dll.NewProc("QueryPerformanceCounter")
	historyNow = func() time.Time {
		ticks := read(counter)
		return time.Unix(ticks/freq, ticks%freq*1e9/freq)
	}
}
