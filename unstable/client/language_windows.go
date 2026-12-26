package client

import "syscall"

// Use the user's UI language, independent of the regional format,
// keyboard layout and shell locale. LANGID's low ten bits are primary.
func systemLanguage() string {
	getUI := syscall.NewLazyDLL("kernel32.dll").NewProc("GetUserDefaultUILanguage")
	if getUI.Find() != nil {
		return ""
	}
	id, _, _ := getUI.Call()
	if id&0x3ff == 0x04 {
		return "zh"
	}
	return "en"
}
