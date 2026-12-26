package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

var pulseName = regexp.MustCompile("^pair-[a-f0-9]{24}$")
var stopDigest = regexp.MustCompile("^[a-f0-9]{64}$")
var assigned = regexp.MustCompile(` CPUs ([0-9]+(,[0-9]+)*), heartbeat [0-9]+ s ago$`)

// A queued peer can occupy the last available cores. Like fetch, this uses
// status and a fixed SSH file operation, never a second queued shell. Only
// the admitted process can execute native code or acknowledge a boundary.
func (r *Runner) pulse(ctx context.Context, name, pin, stop string) (int, error) {
	bad := errors.New("invalid queued peer or pulse")
	if r.Config.QueueCommand == "" || r.Config.Validate("fetch") != nil || !pulseName.MatchString(name) ||
		ValidateFullSHA(pin) != nil || stop != "" && !stopDigest.MatchString(stop) {
		return 1, bad
	}
	st, rc, err := r.queueStatus(ctx, name, io.Discard)
	if rc != 0 || err != nil || st.Commit != pin || st.HeartbeatAgeSec == nil || *st.HeartbeatAgeSec < 0 {
		return 1, bad
	}
	if st.State == StateQueued && stop == "" && *st.HeartbeatAgeSec <= 60 && len(st.Tail) == 0 {
		_, err = fmt.Fprintln(r.out(), "queued")
		return 0, err
	}
	head, _, _ := strings.Cut(st.Raw, "\n")
	cpus := assigned.FindStringSubmatch(QueueControlLine(head))
	finished := st.State == StateFinished && st.ExitCode != nil && *st.ExitCode == 0
	if cpus == nil || !finished && st.State != StateRunning || finished && stop != "" {
		return 1, bad
	}
	enter, err := enterRun(r.Config, name)
	if err != nil {
		return 1, err
	}
	// The producer atomically replaces the pulse. Pin one inode through the
	// read and never follow an out symlink or consume an unbounded body.
	script := enter + `
private() {
  case "$(stat -Lc '%u:%a:%h' -- "$1")" in
    "$(id -u):600:1"|"$(id -u):600:0") ;; # atomic replacement after open
    *) exit 2 ;;
  esac
}
[ "$(stat -Lc '%u:%a' out)" = "$(id -u):700" ]
[ "$(head -c 66 commit)" = ` + pin + ` ]
if [ ! -e out/pulse ]; then test ! -L out/pulse; exit 0; fi
test ! -L out/pulse && test -f out/pulse || exit 2
exec 3<out/pulse
private /proc/self/fd/3
test "$(stat -Lc %s /proc/self/fd/3)" -le 8192
`
	if !finished {
		script += `age=$(($(date +%s)-$(stat -Lc %Y /proc/self/fd/3)))
test "$age" -ge 0 && test "$age" -le 60 || exit 2
`
	}
	if stop != "" {
		script += "test ! -e exit\nmkdir -- out/stop-" + stop + "\n"
	}
	script += "head -c 8193 <&3\n"
	cmd := r.execCmd(ctx, r.Config.sshBin(), r.sshArgs(script)...)
	cmd.Stderr = r.errOut()
	b, err := cmd.Output()
	if err != nil || len(b) > 8192 || bytes.ContainsAny(b, "\r\n") || len(b) == 0 && (finished || stop != "") {
		return 1, bad
	}
	// A terminal native snapshot alone cannot turn a timeout into a success.
	// Require the exact scheduler exit and the final pulse commitment.
	log := fmt.Sprintf("%x", sha256.Sum256(b))
	if (finished || len(st.Tail) > 0) && (len(st.Tail) != 1 || st.Tail[0] != log) {
		return 1, bad
	}
	_, err = fmt.Fprintf(r.out(), "%s %s\n%s\n", st.State, cpus[1], b)
	return 0, err
}
