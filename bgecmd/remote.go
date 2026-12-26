package bgecmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"bge.invalid/engine/gate/remote"
)

// Strip transport options only. The composed gate owns all other parsing.
func remoteGateArgs(args []string) ([]string, string, error) {
	var forward []string
	dest := ""
	seenRemote := false
	for i := 0; i < len(args); i++ {
		key, value, inline := strings.Cut(args[i], "=")
		switch key {
		case "--remote":
			if seenRemote || inline {
				return nil, "", fmt.Errorf("use --remote once, without a value")
			}
			seenRemote = true
		case "--out", "-out":
			if !inline && i+1 < len(args) {
				i++
				value = args[i]
			}
			if dest != "" || value == "" || strings.HasPrefix(value, "-") && !inline {
				return nil, "", fmt.Errorf("expected --out NEW_DIR once")
			}
			dest = value
		default:
			forward = append(forward, args[i])
		}
	}
	if !seenRemote || len(forward) == 0 || strings.HasPrefix(forward[0], "-") {
		return nil, "", fmt.Errorf("usage: bge gate NAME --game ID --remote [--out NEW_DIR]")
	}
	return forward, dest, nil
}

func runRemoteGate(ctx context.Context, args []string, out io.Writer) int {
	forward, dest, err := remoteGateArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	cfg, err := remote.LoadConfig(remote.Overrides{}, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if dest == "" {
		dir, err := os.MkdirTemp("", "bge-gate-*")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		dest = filepath.Join(dir, "evidence")
		defer os.Remove(dir) // only if empty
	}
	code, err := remote.New(cfg, "", out, os.Stderr).GateEvidence(ctx, forward, dest)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	} else if code >= 0 && code != 255 {
		fmt.Fprintln(os.Stderr, "local evidence", dest)
	}
	return code
}
