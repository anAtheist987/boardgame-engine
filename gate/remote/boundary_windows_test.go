package remote

import "testing"

func TestNoWindow(t *testing.T) {
	r := New(testConfig(), "", nil, nil)
	for _, bin := range []string{"git", "ssh"} {
		attr := r.execCmd(t.Context(), bin).SysProcAttr
		if attr == nil || !attr.HideWindow || attr.CreationFlags&0x08000000 == 0 {
			t.Error(bin)
		}
	}
}
