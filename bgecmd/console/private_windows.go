package console

import (
	"crypto/rand"
	"path/filepath"
	"syscall"
	"unsafe"
)

// Adapted from drivers/launcher/private_windows.go for human bindings.
// Windows ignores the Unix permission bits on MkdirTemp. Set a protected
// DACL at creation and let files and subdirectories inherit it.
func privateDir(root string) (string, error) {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return "", err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	sid, err := user.User.Sid.String()
	if err != nil {
		return "", err
	}
	sddl, err := syscall.UTF16PtrFromString("D:P(A;OICI;FA;;;" + sid + ")")
	if err != nil {
		return "", err
	}
	convert := syscall.NewLazyDLL("advapi32.dll").NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	var sd uintptr
	ok, _, err := convert.Call(uintptr(unsafe.Pointer(sddl)), 1, uintptr(unsafe.Pointer(&sd)), 0)
	if ok == 0 {
		return "", err
	}
	defer syscall.LocalFree(syscall.Handle(sd))
	sa := syscall.SecurityAttributes{Length: uint32(unsafe.Sizeof(syscall.SecurityAttributes{})), SecurityDescriptor: sd}
	dir := filepath.Join(root, "bge-human-"+rand.Text())
	name, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return "", err
	}
	return dir, syscall.CreateDirectory(name, &sa)
}
