//go:build unix

package console

import "os"

func privateDir(root string) (string, error) {
	return os.MkdirTemp(root, "bge-human-")
}
