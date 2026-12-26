//go:build !linux

package paired

import "io"

func admit(Manifest, []byte, io.Writer) error { return refused }
