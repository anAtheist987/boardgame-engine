package remote

import (
	"os/exec"
	"syscall"
	"unsafe"
)

var (
	dll        = syscall.NewLazyDLL("kernel32.dll")
	createJob  = dll.NewProc("CreateJobObjectW")
	setInfo    = dll.NewProc("SetInformationJobObject")
	assign     = dll.NewProc("AssignProcessToJobObject")
	first      = dll.NewProc("Thread32First")
	next       = dll.NewProc("Thread32Next")
	openThread = dll.NewProc("OpenThread")
	resume     = dll.NewProc("ResumeThread")
)

// Start suspended: no provider code can run or spawn a descendant before
// assignment to our private kill-on-close job. os/exec closes the initial
// thread handle, so reacquire that thread through the Toolhelp snapshot.
func start(cmd *exec.Cmd) (func(), error) {
	const createNoWindow = 0x08000000
	const createSuspended = 4
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow | createSuspended}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	kill, err := contain(uint32(cmd.Process.Pid))
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	return kill, err
}

func contain(pid uint32) (func(), error) {
	job, _, err := createJob.Call(0, 0)
	if job == 0 {
		return nil, err
	}
	kill := func() { syscall.CloseHandle(syscall.Handle(job)) }
	success := false
	defer func() {
		if !success {
			kill()
		}
	}()
	// JOBOBJECT_EXTENDED_LIMIT_INFORMATION. BasicLimitInformation
	// starts with two LARGE_INTEGER values followed by LimitFlags.
	var limits [18]uint64
	limits[2] = 0x2000 // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	size := unsafe.Sizeof(limits)
	if unsafe.Sizeof(uintptr(0)) == 4 {
		size = 112
	}
	if ok, _, err := setInfo.Call(job, 9, uintptr(unsafe.Pointer(&limits)), size); ok == 0 {
		return nil, err
	}
	proc, err := syscall.OpenProcess(0x100|1, false, pid) // SET_QUOTA | TERMINATE
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(proc)
	if ok, _, err := assign.Call(job, uintptr(proc)); ok == 0 {
		return nil, err
	}
	snap, err := syscall.CreateToolhelp32Snapshot(4, 0) // TH32CS_SNAPTHREAD
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(snap)
	var e struct{ Size, Usage, TID, PID, Base, Delta, Flags uint32 }
	for walk := first; ; walk = next {
		e.Size = uint32(unsafe.Sizeof(e))
		if ok, _, err := walk.Call(uintptr(snap), uintptr(unsafe.Pointer(&e))); ok == 0 {
			return nil, err
		}
		if e.PID != pid {
			continue
		}
		h, _, err := openThread.Call(2, 0, uintptr(e.TID)) // THREAD_SUSPEND_RESUME
		if h == 0 {
			return nil, err
		}
		defer syscall.CloseHandle(syscall.Handle(h))
		if n, _, err := resume.Call(h); n != 1 {
			return nil, err
		}
		success = true
		return kill, nil
	}
}
