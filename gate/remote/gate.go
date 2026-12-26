package remote

import (
	"context"
	"crypto/rand"
	"fmt"
)

// GateEvidence builds the checkout's composed command and runs the gate in
// the foreground. Only the evidence bundle travels back to the caller.
// args excludes "gate", the local destination and the transport switch.
func (r *Runner) GateEvidence(ctx context.Context, args []string, dest string) (int, error) {
	cfg := r.Config
	if err := cfg.Validate("start"); err != nil {
		return 1, err
	}
	dest, err := newDestination(dest)
	if err != nil {
		return 2, err
	}
	words, err := JoinArgs(args)
	if err != nil {
		return 2, err
	}
	name := "gate-" + rand.Text()
	sha, err := r.transfer(ctx, "HEAD")
	if err != nil {
		return 1, err
	}
	// Place the composed executable where the catalog finds its installed root.
	// Invoke it directly so a negative verdict keeps its exact status.
	job := `[ ! -L bin ] && [ ! -L bin/bge ] || exit 2
mkdir -p -- bin || exit 2
go build -tags bge_test -o ./bin/bge ./cmd/bge &&
./bin/bge gate ` + words + ` --out "$BGE_OUT/evidence"
`
	var code int
	if cfg.QueueCommand != "" {
		code, err = r.submit(ctx, "gate", name, sha, job)
	} else {
		code, err = r.directEvidence(ctx, name, sha, job)
	}
	if err != nil || code == 255 || code < 0 {
		return code, err
	}
	command, err := BuildFetchCommand(cfg, name)
	if err != nil {
		return 1, err
	}
	fetchCode, fetchErr := r.receive(ctx, command, dest, "out/evidence", Status{Commit: sha, ExitCode: &code})
	if fetchCode != 0 || fetchErr != nil {
		if code == 0 {
			code = fetchCode
		}
		return code, fmt.Errorf("retrieve evidence for %s (fetch exit %d): %v", name, fetchCode, fetchErr)
	}
	return code, nil
}

func (r *Runner) directEvidence(ctx context.Context, name, sha, job string) (int, error) {
	cfg := r.Config
	init, err := reserve(cfg, name)
	if err != nil {
		return 1, err
	}
	env, err := environment(cfg)
	if err != nil {
		return 1, err
	}
	co, err := checkout(cfg, sha)
	if err != nil {
		return 1, err
	}
	script := init + `trap 'rm -rf -- "$run/src"' EXIT
` + co + `echo "$sha" > "$run/commit"
: > "$run/log"
rc=0
(
` + env + job + `) </dev/null || rc=$?
echo "$rc" > "$run/exit.tmp"
mv -- "$run/exit.tmp" "$run/exit"
exit "$rc"
`
	return r.runSSHScript(ctx, script, r.out(), r.errOut())
}
