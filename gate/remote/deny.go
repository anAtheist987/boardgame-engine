package remote

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// DefaultDenyPatterns are always enforced in addition to Config.DenyPatterns.
// They block environment files, private keys, credential stores, and VCS state.
var DefaultDenyPatterns = []string{
	".env*",
	"*token*",
	"*private_key*",
	"*private-key*",
	"id_*_sk*",
	"*.priv",
	"*.der",
	".git-credentials",
	"*.env",
	"*.pem",
	"*.key",
	"*.p12",
	"*.pfx",
	"*.jks",
	"*.keystore",
	"*.ppk",
	"*.kdbx",
	"*.gpg",
	"*.secret",
	"id_rsa",
	"id_rsa.*",
	"id_dsa",
	"id_dsa.*",
	"id_ecdsa",
	"id_ecdsa.*",
	"id_ed25519",
	"id_ed25519.*",
	"authorized_keys",
	"known_hosts",
	"credentials",
	"credentials.*",
	"secrets.*",
	"service-account*.json",
	".netrc",
	".npmrc",
	".pypirc",
	"**/.git/**",
	"**/.ssh/**",
	"**/.gnupg/**",
	"**/.aws/**",
	".git",
	".ssh",
	".gnupg",
	".aws",
}

// MatchPattern matches a slash-separated relative path against a glob pattern
// supporting '*', '?', '[...]', and '**' (zero or more directory segments).
func MatchPattern(pattern, rel string) (bool, error) {
	p := path.Clean(strings.ReplaceAll(pattern, "\\", "/"))
	r := path.Clean(strings.ReplaceAll(rel, "\\", "/"))
	if p == "." || r == "." || r == "" {
		return false, nil
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(r, "/") {
		return false, errors.New("pattern and path must be relative")
	}
	pSegs := strings.Split(p, "/")
	rSegs := strings.Split(r, "/")
	return matchSegments(pSegs, rSegs)
}

func matchSegments(pSegs, rSegs []string) (bool, error) {
	if len(pSegs) == 0 {
		return len(rSegs) == 0, nil
	}
	if pSegs[0] == "**" {
		if len(pSegs) == 1 {
			return true, nil
		}
		for i := 0; i <= len(rSegs); i++ {
			ok, err := matchSegments(pSegs[1:], rSegs[i:])
			if err != nil {
				return false, err
			}
			if ok {
				return true, nil
			}
		}
		return false, nil
	}
	if len(rSegs) == 0 {
		return false, nil
	}
	ok, err := path.Match(pSegs[0], rSegs[0])
	if err != nil {
		return false, fmt.Errorf("bad pattern segment %q: %w", pSegs[0], err)
	}
	if !ok {
		return false, nil
	}
	return matchSegments(pSegs[1:], rSegs[1:])
}

// IsDenied reports whether rel matches any built-in or extra deny pattern.
// Patterns without '/' match both the full path and the basename (case-insensitive
// for safety on case-insensitive hosts).
func IsDenied(rel string, extra []string) (bool, string, error) {
	clean := path.Clean(strings.ReplaceAll(rel, "\\", "/"))
	if clean == "." || clean == "" || strings.HasPrefix(clean, "/") {
		return true, "invalid-path", nil
	}
	for _, seg := range strings.Split(clean, "/") {
		if seg == ".." {
			return true, "parent-traversal", nil
		}
	}
	lowerRel := strings.ToLower(clean)
	parts := strings.Split(lowerRel, "/")

	check := func(patterns []string) (bool, string, error) {
		for _, raw := range patterns {
			pat := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/")))
			if pat == "" {
				continue
			}
			if !strings.Contains(pat, "/") {
				for _, base := range parts {
					ok, err := path.Match(pat, base)
					if err != nil {
						return false, "", fmt.Errorf("deny pattern %q: %w", raw, err)
					}
					if ok {
						return true, raw, nil
					}
				}
				continue
			}
			ok, err := MatchPattern(pat, lowerRel)
			if err != nil {
				return false, "", fmt.Errorf("deny pattern %q: %w", raw, err)
			}
			if ok {
				return true, raw, nil
			}
		}
		return false, "", nil
	}

	if denied, pat, err := check(DefaultDenyPatterns); denied || err != nil {
		return denied, pat, err
	}
	return check(extra)
}

// CollectInputs gathers regular files under repoRoot matching patterns,
// skipping any file matched by DefaultDenyPatterns or extraDeny. It only
// descends into directories matched by the explicit pattern segments so it
// never performs an unbounded recursive scan of the repository root.
func CollectInputs(repoRoot string, patterns, extraDeny []string) ([]string, error) {
	if len(patterns) == 0 {
		return nil, errors.New("input pattern list is empty")
	}
	root, err := os.OpenRoot(repoRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	seen := make(map[string]struct{})
	for _, raw := range patterns {
		pat := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
		if pat == "" {
			return nil, errors.New("input pattern is empty")
		}
		if strings.HasPrefix(pat, "/") {
			return nil, fmt.Errorf("input pattern %q must be relative", raw)
		}
		if strings.Contains(pat, "..") {
			return nil, fmt.Errorf("input pattern %q must not contain '..'", raw)
		}
		if err := rejectControlLines(pat); err != nil {
			return nil, fmt.Errorf("input pattern %q: %w", raw, err)
		}
		segs := strings.Split(path.Clean(pat), "/")
		if segs[0] == "**" || (segs[0] == "*" && len(segs) == 1) || strings.Contains(pat, ":") {
			return nil, fmt.Errorf("input pattern %q is too broad; specify a subdirectory", raw)
		}
		if err := walkPattern(root, "", segs, seen); err != nil {
			return nil, fmt.Errorf("pattern %q: %w", raw, err)
		}
	}

	out := make([]string, 0, len(seen))
	for rel := range seen {
		denied, _, err := IsDenied(rel, extraDeny)
		if err != nil {
			return nil, err
		}
		if denied {
			continue
		}
		file, _, err := inputFile(root, rel)
		if errors.Is(err, errUnsafeInput) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := file.Close(); err != nil {
			return nil, err
		}
		out = append(out, rel)
	}
	sort.Strings(out)
	return out, nil
}

func walkPattern(root *os.Root, relDir string, segs []string, seen map[string]struct{}) error {
	if len(segs) == 0 {
		if relDir == "" {
			return nil
		}
		info, err := root.Lstat(filepath.FromSlash(relDir))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if info.Mode().IsRegular() {
			seen[relDir] = struct{}{}
		}
		return nil
	}

	seg := segs[0]
	rest := segs[1:]
	if seg == "**" {
		if err := walkPattern(root, relDir, rest, seen); err != nil {
			return err
		}
		entries, err := readDirectory(root, relDir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		for _, e := range entries {
			name := e.Name()
			if name == ".git" || name == ".ssh" || name == ".gnupg" || name == ".aws" {
				continue
			}
			next := name
			if relDir != "" {
				next = relDir + "/" + name
			}
			if e.Type()&fs.ModeSymlink != 0 {
				continue
			}
			if !e.IsDir() {
				if len(rest) == 0 && e.Type().IsRegular() {
					seen[next] = struct{}{}
				}
				continue
			}
			if err := walkPattern(root, next, segs, seen); err != nil {
				return err
			}
		}
		return nil
	}

	// Static segment: avoid listing parent directory.
	if !strings.ContainsAny(seg, "*?[") {
		next := seg
		if relDir != "" {
			next = relDir + "/" + seg
		}
		info, err := root.Lstat(filepath.FromSlash(next))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if len(rest) == 0 {
			if info.Mode().IsRegular() {
				seen[next] = struct{}{}
			}
			return nil
		}
		if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
			return nil
		}
		return walkPattern(root, next, rest, seen)
	}

	entries, err := readDirectory(root, relDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		name := e.Name()
		ok, err := path.Match(seg, name)
		if err != nil {
			return fmt.Errorf("bad segment %q: %w", seg, err)
		}
		if !ok {
			continue
		}
		next := name
		if relDir != "" {
			next = relDir + "/" + name
		}
		if len(rest) == 0 {
			if e.Type().IsRegular() {
				seen[next] = struct{}{}
			}
			continue
		}
		if e.Type()&fs.ModeSymlink != 0 || !e.IsDir() {
			continue
		}
		if err := walkPattern(root, next, rest, seen); err != nil {
			return err
		}
	}
	return nil
}

func readDirectory(root *os.Root, rel string) ([]os.DirEntry, error) {
	dir, err := root.Open(filepath.FromSlash(path.Clean(rel)))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return dir.ReadDir(-1)
}

var errUnsafeInput = errors.New("unsafe input")

// Root confines lookups even if a parent is replaced. Forbid aliases too:
// the name checked against the deny list must be the actual file name.
func inputFile(root *os.Root, rel string) (*os.File, os.FileInfo, error) {
	if !fs.ValidPath(rel) || rel == "." {
		return nil, nil, errUnsafeInput
	}
	prefix := ""
	for _, seg := range strings.Split(rel, "/") {
		if !portableName(seg) {
			return nil, nil, errUnsafeInput
		}
		prefix = path.Join(prefix, seg)
		if prefix == rel {
			break
		}
		st, err := root.Lstat(filepath.FromSlash(prefix))
		if err != nil {
			return nil, nil, err
		}
		if !st.IsDir() {
			return nil, nil, errUnsafeInput
		}
	}
	name := filepath.FromSlash(rel)
	st, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, nil, errUnsafeInput
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) || !singleLink(f, opened) {
		f.Close()
		return nil, nil, errUnsafeInput
	}
	return f, opened, nil
}
