package phase

import (
	"syscall"
	"unsafe"
)

// Go's interrupt-time clock can give a zero duration for a complete
// persistent call. Use QPC for both the outer and nested intervals.
var (
	kernel    = syscall.NewLazyDLL("kernel32.dll")
	counter   = kernel.NewProc("QueryPerformanceCounter")
	frequency = query(kernel.NewProc("QueryPerformanceFrequency"))
)

func query(proc *syscall.LazyProc) int64 {
	var v int64
	if ok, _, _ := proc.Call(uintptr(unsafe.Pointer(&v))); ok == 0 {
		panic("performance clock unavailable")
	}
	return v
}

func Now() int64 {
	n := query(counter)
	return n/frequency*1e9 + n%frequency*1e9/frequency
}
