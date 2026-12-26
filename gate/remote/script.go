package remote

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

func envExports(cfg Config) ([]string, error) {
	var lines []string
	if len(cfg.PathPrefix) > 0 {
		quoted := make([]string, len(cfg.PathPrefix))
		for i, p := range cfg.PathPrefix {
			q, err := Quote(p)
			if err != nil {
				return nil, fmt.Errorf("pathPrefix[%d]: %w", i, err)
			}
			quoted[i] = q
		}
		lines = append(lines, `export PATH=`+strings.Join(quoted, ":")+`:"$PATH"`)
	}
	for _, kv := range cfg.EffectiveEnv() {
		if err := ValidateEnvKey(kv.K); err != nil {
			return nil, err
		}
		q, err := Quote(kv.V)
		if err != nil {
			return nil, fmt.Errorf("env %s: %w", kv.K, err)
		}
		lines = append(lines, "export "+kv.K+"="+q)
	}
	return lines, nil
}

// All path expressions here have first passed Config.Validate or ValidateName.
// realpath -m resolves existing ancestors, including dangling symlinks, before
// creating any directory. Roots are private to the configured remote account.
const prelude = `set -e
umask 077
physical() {
  resolved=$(realpath -m -- "$1") && [ "$resolved" = "$1" ] ||
    { echo 'unsafe remote path' >&2; exit 2; }
}
`

func environment(cfg Config) (string, error) {
	exports, err := envExports(cfg)
	return strings.Join(exports, "\n") + "\n", err
}

// Direct scripts would skip admission. Use the Runner methods for queued hosts.
func (cfg Config) validateDirect(mode string) error {
	if cfg.QueueCommand != "" {
		return fmt.Errorf("direct %s script disabled by queueCommand", mode)
	}
	return cfg.Validate(mode)
}

func BuildShellScript(cfg Config, args []string) (string, error) {
	if err := cfg.validateDirect("sh"); err != nil {
		return "", err
	}
	cmd, err := ComposeCommand(args)
	if err != nil {
		return "", err
	}
	env, err := environment(cfg)
	if err != nil {
		return "", err
	}
	script := prelude
	if cfg.WorkRoot != "" {
		root, err := Quote(cfg.WorkRoot)
		if err != nil {
			return "", err
		}
		script += "physical " + root + "\nmkdir -p -- " + root + "\ncd -- " + root + "\n"
	}
	return script + env + cmd + " </dev/null\n", nil
}

// Each checkout is new. A previously executed job may have changed tracked
// files, left links or modified Git configuration in its own working tree.
func checkout(cfg Config, sha string) (string, error) {
	if err := ValidateFullSHA(sha); err != nil {
		return "", err
	}
	repo, err := Quote(cfg.RepoPath)
	if err != nil {
		return "", err
	}
	inputs, err := Quote(cfg.InputsRoot)
	if err != nil {
		return "", err
	}
	return "repo=" + repo + "\nsha=" + sha + "\ninputs=" + inputs + "\n" + `physical "$repo"
git clone -q --no-checkout -- "$repo" "$run/src"
cd -- "$run/src"
git fetch -q --no-tags -- origin "refs/gate/$sha"
git checkout -q --detach "$sha" --
if [ -n "$inputs" ]; then
  physical "$inputs"
  if [ -d "$inputs" ]; then
    bad=$(find "$inputs" \( -name .git -o ! -type f ! -type d \) -print -quit)
    [ -z "$bad" ]
    links=$(find . -type l -print -quit)
    [ -z "$links" ]
    cp -Rn --reflink=auto -- "$inputs/." .
  fi
fi
mkdir -- "$run/out"
export BGE_OUT="$run/out"
`, nil
}

func BuildGateScript(cfg Config, sha string, args []string) (string, error) {
	if err := cfg.validateDirect("gate"); err != nil {
		return "", err
	}
	cmd, err := ComposeCommand(args)
	if err != nil {
		return "", err
	}
	co, err := checkout(cfg, sha)
	if err != nil {
		return "", err
	}
	root, err := Quote(cfg.WorkRoot)
	if err != nil {
		return "", err
	}
	env, err := environment(cfg)
	if err != nil {
		return "", err
	}
	return prelude + "root=" + root + "\n" + `physical "$root"
mkdir -p -- "$root"
run=$(mktemp -d -- "$root/gate.XXXXXXXXXXXX")
trap 'rm -rf -- "$run"' EXIT
` + co + `echo "[remote] $sha on $(hostname) with $(nproc) cores"
rc=0
(
` + env + cmd + `
) </dev/null || rc=$?
echo "[remote] exit $rc"
exit "$rc"
`, nil
}

func runPath(cfg Config, name string) (string, error) {
	if err := ValidateName(name); err != nil {
		return "", err
	}
	dir, err := ContainPath("runsRoot", cfg.RunsRoot, path.Join(cfg.RunsRoot, name))
	if err != nil {
		return "", err
	}
	return Quote(dir)
}

func reserve(cfg Config, name string) (string, error) {
	run, err := runPath(cfg, name)
	if err != nil {
		return "", err
	}
	root, err := Quote(cfg.RunsRoot)
	if err != nil {
		return "", err
	}
	return prelude + "root=" + root + "\nrun=" + run + "\n" + `physical "$root"
mkdir -p -- "$root"
if ! mkdir -- "$run"; then
  if [ -e "$run" ] || [ -L "$run" ]; then echo '[remote] run already exists' >&2; exit 3; fi
  exit 1
fi
trap 'echo failed > "$run/failed"' ERR
`, nil
}

func BuildStartScript(cfg Config, name, sha string, args []string) (string, error) {
	if err := cfg.validateDirect("start"); err != nil {
		return "", err
	}
	init, err := reserve(cfg, name)
	if err != nil {
		return "", err
	}
	co, err := checkout(cfg, sha)
	if err != nil {
		return "", err
	}
	cmd, err := ComposeCommand(args)
	if err != nil {
		return "", err
	}
	env, err := environment(cfg)
	if err != nil {
		return "", err
	}
	// Interpolated arguments cannot contain line breaks. The quoted delimiter
	// defers all expansions until the detached process owns the job.
	return init + co + `echo "$sha" > "$run/commit"
: > "$run/log"
cat > "$run/job.sh" <<'END_JOB'
set -e
run=$1
cd -- "$run/src"
heartbeat() { date +%s > "$run/heartbeat.tmp" && mv -f -- "$run/heartbeat.tmp" "$run/heartbeat"; }
heartbeat
# Only the wrapper keeps the pipe open. EOF wakes the timer even on abrupt exit.
exec 8> >(
  while :; do
    # read returns 1 on EOF and >128 on timeout.
    read -r -t 20 && break
    [ "$?" -gt 128 ] || break
    heartbeat || break
  done
)
# Publish the already locked inode. The number is for display only.
exec 9> "$run/pid.tmp"
flock -n 9
echo "$$" >&9
mv -- "$run/pid.tmp" "$run/pid"
set +e
(
exec 8>&- 9>&-
` + env + cmd + `
) 2>&1 | cat > "$run/log" 8>&- 9>&-
codes=("${PIPESTATUS[@]}")
exec 8>&-
wait
rc=${codes[0]}
if [ "${codes[1]}" != 0 ]; then rc=1; fi
set -e
echo "$rc" > "$run/exit.tmp"
mv -f -- "$run/exit.tmp" "$run/exit"
exit "$rc"
END_JOB
nohup setsid bash "$run/job.sh" "$run" >/dev/null 2>&1 </dev/null &
for i in {1..100}; do
  if [ -s "$run/pid" ]; then
    echo "[remote] started ` + name + ` at ` + sha[:12] + ` pid $(cat "$run/pid")"
    exit 0
  fi
  sleep .05
done
echo failed > "$run/failed"
exit 1
`, nil
}

func enterRun(cfg Config, name string) (string, error) {
	run, err := runPath(cfg, name)
	if err != nil {
		return "", err
	}
	return prelude + "run=" + run + "\n" + `physical "$run"
cd -- "$run" 2>/dev/null || { echo '[remote] no such run' >&2; exit 4; }
for file in pid heartbeat commit exit log failed; do
  [ ! -L "$file" ] && { [ ! -e "$file" ] || [ -f "$file" ]; } || exit 2
done
[ ! -L out ] || exit 2
`, nil
}

func BuildStatusScript(cfg Config, name string) (string, error) {
	if err := cfg.validateDirect("status"); err != nil {
		return "", err
	}
	enter, err := enterRun(cfg, name)
	if err != nil {
		return "", err
	}
	// Concurrent readers take shared locks. Only a conflict with the wrapper's
	// exclusive lock proves liveness. Recheck exit after probing for closure.
	return enter + `lock=starting
if [ ! -f exit ] && [ ! -f failed ] && [ -f pid ]; then
  exec 9<pid
  IFS= read -r -d '' -n 12 pid <&9 && exit 2
  pid=${pid%$'\n'}
  [[ $pid =~ ^[1-9][0-9]{0,9}$ ]] && (( pid > 1 && pid <= 2147483647 )) || exit 2
  lock=0
  flock -s -n -E 3 9 || lock=$?
  [[ $lock == 0 || $lock == 3 ]] || exit 2
fi
if [ -f exit ]; then
  rc=$(cat exit)
  [[ $rc =~ ^[0-9]{1,3}$ ]] || exit 2
  echo "[remote] finished, exit $rc"
elif [ -f failed ]; then
  echo '[remote] dead without exit code'
elif [ "$lock" = starting ]; then
  echo '[remote] starting'
elif [ "$lock" = 0 ]; then
  echo '[remote] dead without exit code'
else
  hb=$(cat heartbeat 2>/dev/null || echo 0)
  [[ $hb =~ ^[0-9]{1,12}$ ]] || exit 2
  age=$(( $(date +%s) - 10#$hb ))
  state=running
  if [ "$age" -gt 60 ]; then state=stale; fi
  echo "[remote] $state, heartbeat $age s ago"
fi
lines=0
if [ -f log ]; then lines=$(wc -l < log); fi
echo "commit $(cut -c1-12 commit 2>/dev/null || echo unknown), log $lines lines, out $(du -sh out 2>/dev/null | cut -f1)"
tail -n 15 log 2>/dev/null || true
`, nil
}

func BuildFetchCommand(cfg Config, name string) (string, error) {
	return fetchCommand(cfg, name, "")
}

func fetchCommand(cfg Config, name, file string) (string, error) {
	if err := cfg.Validate("fetch"); err != nil {
		return "", err
	}
	enter, err := enterRun(cfg, name)
	if err != nil {
		return "", err
	}
	check := enter + `[ -s exit ] || { echo '[remote] run not finished' >&2; exit 5; }
[ -d out ] && [ -f log ] && [ -s commit ] || exit 2
`
	if file == "" {
		return check + `tar -C "$run" -cf - -- out log commit exit`, nil
	}
	// One portable leaf below out, with the same status and run metadata.
	// Never allow a path, a link or recursive selection of a subtree.
	if ValidateName(file) != nil || !portableName(file) {
		return "", fmt.Errorf("invalid artifact name")
	}
	return check + `file=out/` + file + `
[ -f "$file" ] && [ ! -L "$file" ] || exit 2
[ "$(stat -c %h -- "$file")" = 1 ] && [ "$(stat -c %s -- "$file")" -le ` + strconv.Itoa(maxLeaf) + ` ] || exit 2
tar -C "$run" -cf - --no-recursion -- out log commit exit "$file"`, nil
}

func BuildInputsCommand(cfg Config) (string, error) {
	if err := cfg.Validate("inputs"); err != nil {
		return "", err
	}
	root, err := Quote(cfg.InputsRoot)
	if err != nil {
		return "", err
	}
	return prelude + "inputs=" + root + "\n" + `physical "$inputs"
mkdir -p -- "$inputs"
bad=$(find "$inputs" ! -type d ! -type f -print -quit)
[ -z "$bad" ]
tar -C "$inputs" --unlink-first -xf - --
du -sh -- "$inputs"`, nil
}
