// Package remote executes verification gates, detached jobs, shell commands,
// artifact fetches, and input syncs on a remote POSIX host over system ssh and
// git binaries without local shells or third-party dependencies.
package remote

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
)

var (
	reSafeBare  = regexp.MustCompile(`^[A-Za-z0-9_./:=+@,-]+$`)
	reRunName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	reHexSHA    = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
	reFullSHA   = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	reCommitArg = regexp.MustCompile(`^[A-Za-z0-9._/~^+@-]+$`)
	reGitRemote = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
	reHost      = regexp.MustCompile(`^[A-Za-z0-9._:@\[\]-]+$`)
	reEnvKey    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// Quote formats s as a single POSIX shell word. It rejects NUL bytes, LF, and CR
// so interpolated values can never inject extra commands into a remote script.
func Quote(s string) (string, error) {
	if err := rejectControlLines(s); err != nil {
		return "", err
	}
	if s == "" {
		return "''", nil
	}
	if reSafeBare.MatchString(s) {
		return s, nil
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'", nil
}

// JoinArgs quotes every element with Quote and joins them with single spaces.
func JoinArgs(args []string) (string, error) {
	if len(args) == 0 {
		return "", errors.New("command is empty")
	}
	out := make([]string, len(args))
	for i, a := range args {
		q, err := Quote(a)
		if err != nil {
			return "", fmt.Errorf("arg %d: %w", i, err)
		}
		out[i] = q
	}
	return strings.Join(out, " "), nil
}

// ComposeCommand builds the remote command invocation. A single element is
// treated as a remote shell command string and wrapped in `bash -c <quoted>` so
// shell operators work while keeping wrapper scripts safe from breakout. Two or
// more elements are executed directly with every argument strictly quoted.
func ComposeCommand(args []string) (string, error) {
	if len(args) == 0 {
		return "", errors.New("command is empty")
	}
	if strings.HasPrefix(args[0], "-") || strings.TrimSpace(args[0]) == "" {
		return "", errors.New("invalid command name")
	}
	if len(args) == 1 {
		q, err := Quote(args[0])
		if err != nil {
			return "", fmt.Errorf("command: %w", err)
		}
		return "bash -c " + q, nil
	}
	words, err := JoinArgs(args)
	if err != nil {
		return "", err
	}
	// Force argv semantics even for shell keywords, builtins and assignments.
	return "bash -c '\"$@\"' -- " + words, nil
}

func rejectControlLines(s string) error {
	if strings.ContainsRune(s, '\x00') {
		return errors.New("value contains NUL byte")
	}
	if strings.ContainsAny(s, "\r\n") {
		return errors.New("value contains newline")
	}
	return nil
}

// ValidateName enforces a strict safe identifier for detached run names.
func ValidateName(name string) error {
	if name == "" {
		return errors.New("run name is empty")
	}
	if err := rejectControlLines(name); err != nil {
		return fmt.Errorf("run name: %w", err)
	}
	if strings.Contains(name, "..") {
		return fmt.Errorf("run name %q must not contain '..'", name)
	}
	if !reRunName.MatchString(name) {
		return fmt.Errorf("run name %q must match %s", name, reRunName.String())
	}
	return nil
}

// ValidateSHA checks that sha is a lowercase hexadecimal commit prefix or full SHA.
func ValidateSHA(sha string) error {
	if !reHexSHA.MatchString(sha) {
		return fmt.Errorf("commit SHA %q must be 7-64 lowercase hex characters", sha)
	}
	return nil
}

// ValidateFullSHA checks that sha is a full SHA-1 (40 hex) or SHA-256 (64 hex) digest.
func ValidateFullSHA(sha string) error {
	if !reFullSHA.MatchString(sha) {
		return fmt.Errorf("resolved commit %q must be a full lowercase hex SHA", sha)
	}
	return nil
}

// ValidateCommitArg validates a user-supplied commit selector before passing it
// to git rev-parse.
func ValidateCommitArg(arg string) error {
	if arg == "" {
		return errors.New("commit is empty")
	}
	if err := rejectControlLines(arg); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	if strings.HasPrefix(arg, "-") {
		return fmt.Errorf("commit %q must not start with '-'", arg)
	}
	if strings.Contains(arg, "..") {
		return fmt.Errorf("commit %q must not contain '..'", arg)
	}
	if !reCommitArg.MatchString(arg) {
		return fmt.Errorf("commit %q contains disallowed characters", arg)
	}
	return nil
}

// ValidateHost checks that host is safe to pass as an ssh destination without
// flag injection or shell characters.
func ValidateHost(host string) error {
	if host == "" {
		return errors.New("remote host is empty")
	}
	if err := rejectControlLines(host); err != nil {
		return fmt.Errorf("host: %w", err)
	}
	if strings.HasPrefix(host, "-") {
		return fmt.Errorf("host %q must not start with '-'", host)
	}
	if !reHost.MatchString(host) {
		return fmt.Errorf("host %q contains disallowed characters", host)
	}
	return nil
}

// ValidateGitRemote checks that remote is a safe git remote name.
func ValidateGitRemote(remote string) error {
	if remote == "" {
		return errors.New("git remote is empty")
	}
	if err := rejectControlLines(remote); err != nil {
		return fmt.Errorf("git remote: %w", err)
	}
	if strings.HasPrefix(remote, "-") {
		return fmt.Errorf("git remote %q must not start with '-'", remote)
	}
	if strings.Contains(remote, "..") {
		return fmt.Errorf("git remote %q must not contain '..'", remote)
	}
	if !reGitRemote.MatchString(remote) {
		return fmt.Errorf("git remote %q contains disallowed characters", remote)
	}
	return nil
}

// ValidateRoot verifies that root is a clean, absolute, non-root POSIX path.
func ValidateRoot(label, root string) (string, error) {
	if root == "" {
		return "", fmt.Errorf("%s is empty", label)
	}
	if err := rejectControlLines(root); err != nil {
		return "", fmt.Errorf("%s: %w", label, err)
	}
	if !strings.HasPrefix(root, "/") {
		return "", fmt.Errorf("%s %q must be an absolute POSIX path", label, root)
	}
	if strings.Contains(root, "\\") {
		return "", fmt.Errorf("%s %q must use POSIX forward slashes", label, root)
	}
	for _, seg := range strings.Split(root, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%s %q must not contain '..'", label, root)
		}
	}
	clean := path.Clean(root)
	if clean == "/" {
		return "", fmt.Errorf("%s must not be '/'", label)
	}
	if clean != root {
		return "", fmt.Errorf("%s %q must be a clean path (want %q)", label, root, clean)
	}
	return clean, nil
}

// ContainPath verifies that target is a clean absolute POSIX path strictly
// nested beneath root.
func ContainPath(rootLabel, root, target string) (string, error) {
	cleanRoot, err := ValidateRoot(rootLabel, root)
	if err != nil {
		return "", err
	}
	if target == "" {
		return "", fmt.Errorf("path under %s is empty", rootLabel)
	}
	if err := rejectControlLines(target); err != nil {
		return "", fmt.Errorf("path under %s: %w", rootLabel, err)
	}
	if !strings.HasPrefix(target, "/") {
		return "", fmt.Errorf("path %q must be absolute", target)
	}
	if strings.Contains(target, "\\") {
		return "", fmt.Errorf("path %q must use POSIX forward slashes", target)
	}
	for _, seg := range strings.Split(target, "/") {
		if seg == ".." {
			return "", fmt.Errorf("path %q must not contain '..'", target)
		}
	}
	cleanTarget := path.Clean(target)
	if cleanTarget != target {
		return "", fmt.Errorf("path %q must be clean (want %q)", target, cleanTarget)
	}
	if !strings.HasPrefix(cleanTarget, cleanRoot+"/") {
		return "", fmt.Errorf("path %q is outside %s (%q)", cleanTarget, rootLabel, cleanRoot)
	}
	return cleanTarget, nil
}

// ValidateEnvKey checks that k is a valid POSIX environment variable name.
func ValidateEnvKey(k string) error {
	if !reEnvKey.MatchString(k) {
		return fmt.Errorf("environment variable name %q is invalid", k)
	}
	return nil
}

// ValidateEnvValue rejects control characters that cannot be safely quoted.
func ValidateEnvValue(k, v string) error {
	if err := rejectControlLines(v); err != nil {
		return fmt.Errorf("environment variable %s: %w", k, err)
	}
	return nil
}
