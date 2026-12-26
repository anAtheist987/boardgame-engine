package run

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

// A direct child can inherit an outer kill-on-close job even when breakaway
// succeeds for the inner job. Let the local WMI service create the worker.
// Only the executable and lifecycle arguments cross this boundary.
var (
	ole              = syscall.NewLazyDLL("ole32.dll")
	automation       = syscall.NewLazyDLL("oleaut32.dll")
	locatorClass     = syscall.GUID{Data1: 0x4590f811, Data2: 0x1d3a, Data3: 0x11d0, Data4: [8]byte{0x89, 0x1f, 0, 0xaa, 0, 0x4b, 0x2e, 0x24}}
	locatorInterface = syscall.GUID{Data1: 0xdc12a687, Data2: 0x737f, Data3: 0x11cf, Data4: [8]byte{0x88, 0x4d, 0, 0xaa, 0, 0x4b, 0x2e, 0x24}}
)

type object struct{ methods *[25]uintptr }
type variant struct {
	kind         uint16
	reserved     [3]uint16
	value, extra uintptr
}

func hr(method string, result uintptr) error {
	if int32(result) < 0 {
		return fmt.Errorf("%s: HRESULT %08x", method, uint32(result))
	}
	return nil
}

//go:uintptrescapes
func (o *object) call(slot int, args ...uintptr) error {
	result, _, _ := syscall.SyscallN(o.methods[slot], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return hr(fmt.Sprintf("WMI method %d", slot), result)
}

func (o *object) release() { _ = o.call(2) }

func bstr(s string) uintptr {
	p, _ := syscall.UTF16PtrFromString(s)
	b, _, _ := automation.NewProc("SysAllocString").Call(uintptr(unsafe.Pointer(p)))
	return b
}

func freeString(b uintptr) { automation.NewProc("SysFreeString").Call(b) }

func (o *object) put(name string, v variant) error {
	n := bstr(name)
	defer freeString(n)
	return o.call(5, n, 0, uintptr(unsafe.Pointer(&v)), 0)
}

func (o *object) number(name string) (int, error) {
	n := bstr(name)
	defer freeString(n)
	var v variant
	if err := o.call(4, n, 0, uintptr(unsafe.Pointer(&v)), 0, 0); err != nil {
		return 0, err
	}
	if v.kind != 3 {
		return 0, errors.New("unexpected process result")
	}
	return int(uint32(v.value)), nil
}

func (svc *object) instance(class uintptr, method uintptr) (*object, error) {
	var cls, params, instance *object
	if err := svc.call(6, class, 0, 0, uintptr(unsafe.Pointer(&cls)), 0); err != nil {
		return nil, err
	}
	defer cls.release()
	if method != 0 {
		if err := cls.call(19, method, 0, uintptr(unsafe.Pointer(&params)), 0); err != nil {
			return nil, err
		}
		defer params.release()
		cls = params
	}
	err := cls.call(15, 0, uintptr(unsafe.Pointer(&instance)))
	return instance, err
}

func dispatch(argv []string) (int, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	result, _, _ := ole.NewProc("CoInitializeEx").Call(0, 0)
	if err := hr("COM init", result); err != nil {
		return 0, err
	}
	defer ole.NewProc("CoUninitialize").Call()
	var loc, svc, out *object
	result, _, _ = ole.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&locatorClass)), 0, 1, uintptr(unsafe.Pointer(&locatorInterface)), uintptr(unsafe.Pointer(&loc)))
	if err := hr("WMI locator", result); err != nil {
		return 0, err
	}
	defer loc.release()
	ns := bstr("ROOT\\CIMV2")
	defer freeString(ns)
	if err := loc.call(3, ns, 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&svc))); err != nil {
		return 0, err
	}
	defer svc.release()
	// WMI must impersonate this caller to create a process as this user.
	result, _, _ = ole.NewProc("CoSetProxyBlanket").Call(uintptr(unsafe.Pointer(svc)), 10, 0, 0, 3, 3, 0, 0)
	if err := hr("WMI security", result); err != nil {
		return 0, err
	}
	startup := bstr("Win32_ProcessStartup")
	defer freeString(startup)
	options, err := svc.instance(startup, 0)
	if err != nil {
		return 0, err
	}
	defer options.release()
	if err = options.put("ShowWindow", variant{kind: 3}); err != nil {
		return 0, err
	}
	if err = options.put("CreateFlags", variant{kind: 3, value: workerFlags}); err != nil {
		return 0, err
	}
	process := bstr("Win32_Process")
	defer freeString(process)
	create := bstr("Create")
	defer freeString(create)
	in, err := svc.instance(process, create)
	if err != nil {
		return 0, err
	}
	defer in.release()
	line := ""
	for _, a := range argv {
		if line != "" {
			line += " "
		}
		line += syscall.EscapeArg(a)
	}
	cmd := bstr(line)
	defer freeString(cmd)
	if err = in.put("CommandLine", variant{kind: 8, value: cmd}); err != nil {
		return 0, err
	}
	if err = in.put("ProcessStartupInformation", variant{kind: 13, value: uintptr(unsafe.Pointer(options))}); err != nil {
		return 0, err
	}
	if err = svc.call(24, process, create, 0, 0, uintptr(unsafe.Pointer(in)), uintptr(unsafe.Pointer(&out)), 0); err != nil {
		return 0, err
	}
	defer out.release()
	rc, err := out.number("ReturnValue")
	if err != nil {
		return 0, err
	}
	if rc != 0 {
		return 0, fmt.Errorf("WMI Create: %d", rc)
	}
	return out.number("ProcessId")
}
