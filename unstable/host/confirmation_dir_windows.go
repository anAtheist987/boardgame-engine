package host

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

// As in tablestore, publish the directory by a same-volume, write-through
// rename. Windows has no directory fsync. Never replace an existing entry.
func ensureConfirmationDir(dir string) error {
	info, err := os.Lstat(dir)
	if err == nil {
		if !info.IsDir() || !confirmationPrivate(dir, true) {
			return ErrStore
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return ErrStore
	}
	tmp := filepath.Join(filepath.Dir(dir), ".confirmation-"+rand.Text())
	if makePrivateSlot(tmp) != nil {
		return ErrStore
	}
	defer os.Remove(tmp)
	if !confirmationPrivate(tmp, true) {
		return ErrStore
	}
	from, err := syscall.UTF16PtrFromString(tmp)
	if err != nil {
		return ErrStore
	}
	to, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return ErrStore
	}
	const writeThrough = 8
	move := syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")
	ok, _, _ := move.Call(uintptr(unsafe.Pointer(from)), uintptr(unsafe.Pointer(to)), writeThrough)
	if ok == 0 {
		return ErrStore
	}
	return nil
}

// Follow the owner-only directory recipe in engine/gate/paired/bridge.
// Recheck inherited child permissions on disk, not just requested flags.
var confirmationSecurity = syscall.NewLazyDLL("advapi32.dll")

func slotOwner() (string, error) {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return "", ErrStore
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", ErrStore
	}
	return user.User.Sid.String()
}

func makePrivateSlot(path string) error {
	sid, err := slotOwner()
	if err != nil {
		return ErrStore
	}
	s, err := syscall.UTF16PtrFromString("O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")")
	if err != nil {
		return ErrStore
	}
	var sd syscall.Handle
	ok, _, _ := confirmationSecurity.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW").Call(uintptr(unsafe.Pointer(s)), 1, uintptr(unsafe.Pointer(&sd)), 0)
	if ok == 0 {
		return ErrStore
	}
	defer syscall.LocalFree(sd)
	sa := syscall.SecurityAttributes{SecurityDescriptor: uintptr(sd)}
	sa.Length = uint32(unsafe.Sizeof(sa))
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return ErrStore
	}
	return syscall.CreateDirectory(p, &sa)
}

func confirmationPrivate(path string, dir bool) bool {
	sid, err := slotOwner()
	if err != nil {
		return false
	}
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := syscall.GetFileAttributes(p)
	if err != nil || attrs&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (attrs&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != dir {
		return false
	}
	const ownerAndDACL = 5
	var sd syscall.Handle
	rc, _, _ := confirmationSecurity.NewProc("GetNamedSecurityInfoW").Call(uintptr(unsafe.Pointer(p)), 1, ownerAndDACL, 0, 0, 0, 0, uintptr(unsafe.Pointer(&sd)))
	if rc != 0 {
		return false
	}
	defer syscall.LocalFree(sd)
	var str *uint16
	var n uint32
	ok, _, _ := confirmationSecurity.NewProc("ConvertSecurityDescriptorToStringSecurityDescriptorW").Call(uintptr(sd), 1, ownerAndDACL, uintptr(unsafe.Pointer(&str)), uintptr(unsafe.Pointer(&n)))
	if ok == 0 {
		return false
	}
	defer syscall.LocalFree(syscall.Handle(uintptr(unsafe.Pointer(str))))
	return ownerOnlySlotACL(syscall.UTF16ToString(unsafe.Slice(str, n)), sid, dir)
}
