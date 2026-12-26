package console

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// PowerShell also interprets smart single quotes as delimiters.
func literalPath(path string) bool {
	return validPath(path) && filepath.IsAbs(path) && !strings.ContainsAny(path, "‘’‚‛\u2028\u2029")
}

// Keep IDs out of paths, including valid v1 IDs like CON and A:B.
func (b *binding) provision() error {
	root := os.TempDir()
	if !literalPath(root) {
		return errors.New("invalid work directory")
	}
	dir, err := privateDir(root)
	if err != nil {
		return err
	}
	b.dir = dir
	address := b.live.Endpoint()
	if !validPath(address) || len(address) >= 4096 {
		return errors.New("invalid address")
	}
	return os.WriteFile(filepath.Join(dir, ".bge-seat"), []byte(address+"\n"), 0600)
}

func (b *binding) remove() error {
	if b.dir == "" {
		return nil
	}
	// The human may have added files here. Never recursively delete them.
	if err := os.Remove(filepath.Join(b.dir, ".bge-seat")); err != nil && !os.IsNotExist(err) {
		return err
	}
	// Removing a nonempty directory reports ErrExist on Windows and Unix.
	// Only the workdir may remain. Never suppress a binding or access error.
	if err := os.Remove(b.dir); err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, os.ErrExist) {
		return err
	}
	b.dir = ""
	return nil
}

// Both IDs are wire.ValidID. Quote both absolute paths as shell literals.
// No command is executed by this process.
func (b binding) play(match, exe string) string {
	args := fmt.Sprintf("play -m %s -s %s", match, b.seat)
	if runtime.GOOS == "windows" {
		quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
		return fmt.Sprintf("Push-Location -LiteralPath %s -ErrorAction Stop; try { & %s %s } finally { Pop-Location }", quote(b.dir), quote(exe), args)
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	return fmt.Sprintf("(cd %s && %s %s)", quote(b.dir), quote(exe), args)
}
