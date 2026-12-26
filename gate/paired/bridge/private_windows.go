package bridge

// Protected, inheritable owner-only DACL, following gate/run/host_windows.go
// at 65ce4587. Refuse filesystems which discard it.
import (
	"syscall"
	"unsafe"
)

var advapi = syscall.NewLazyDLL("advapi32.dll")

func OwnerSID() (string, error) {
	tok, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return "", err
	}
	defer tok.Close()
	user, err := tok.GetTokenUser()
	if err != nil {
		return "", err
	}
	sid, err := user.User.Sid.String()
	if err != nil {
		return "", err
	}
	return sid, nil
}

func MakePrivate(dir string) error {
	sid, err := OwnerSID()
	spec := "O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")"
	if err != nil {
		return err
	}
	s, _ := syscall.UTF16PtrFromString(spec)
	var sd syscall.Handle
	ok, _, _ := advapi.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW").Call(
		uintptr(unsafe.Pointer(s)), 1, uintptr(unsafe.Pointer(&sd)), 0)
	if ok == 0 {
		return Invalid
	}
	defer syscall.LocalFree(sd)
	sa := syscall.SecurityAttributes{SecurityDescriptor: uintptr(sd)}
	sa.Length = uint32(unsafe.Sizeof(sa))
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil || syscall.CreateDirectory(p, &sa) != nil || !Private(dir) {
		return Invalid
	}
	return nil
}

func Private(dir string) bool { return access(dir, true, true) }
func PrivateChild(path string, dir bool) bool {
	return access(path, dir, false) && (dir || SingleFile(path))
}

func access(path string, dir, root bool) bool {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attr, err := syscall.GetFileAttributes(p)
	if err != nil || attr&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (attr&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != dir {
		return false
	}
	var sd syscall.Handle
	rc, _, _ := advapi.NewProc("GetNamedSecurityInfoW").Call(uintptr(unsafe.Pointer(p)), 1, 5, 0, 0, 0, 0, uintptr(unsafe.Pointer(&sd)))
	if rc != 0 {
		return false
	}
	defer syscall.LocalFree(sd)
	var str *uint16
	var n uint32
	ok, _, _ := advapi.NewProc("ConvertSecurityDescriptorToStringSecurityDescriptorW").Call(
		uintptr(sd), 1, 5, uintptr(unsafe.Pointer(&str)), uintptr(unsafe.Pointer(&n)))
	if ok == 0 {
		return false
	}
	defer syscall.LocalFree(syscall.Handle(uintptr(unsafe.Pointer(str))))
	sid, err := OwnerSID()
	if err != nil {
		return false
	}
	return AllowedACL(syscall.UTF16ToString(unsafe.Slice(str, n)), sid, dir, root)
}
