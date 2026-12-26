package remote

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const testSHA = "0123456789abcdef0123456789abcdef01234567"

func testConfig() Config {
	return Config{
		Host:          "builder.invalid",
		RepoPath:      "/srv/ci/repo.git",
		WorkRoot:      "/srv/ci/wt",
		RunsRoot:      "/srv/ci/runs",
		InputsRoot:    "/srv/ci/inputs",
		GitRemote:     "ci-remote",
		PathPrefix:    []string{"/usr/local/bin", "/opt/go/bin"},
		Env:           map[string]string{"GOFLAGS": "-buildvcs=false", "GOCACHE": "/srv/ci/gocache"},
		InputPatterns: []string{"data/**"},
		CleanExclude:  []string{"data/keep"},
		Width:         8,
	}
}

func TestQuoteAndCompose(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "''"},
		{"simple", "simple"},
		{"/srv/ci/repo.git", "/srv/ci/repo.git"},
		{"hello world", "'hello world'"},
		{"it's", `'it'"'"'s'`},
		{`a "b" c`, `'a "b" c'`},
		{"$HOME/$(id)", `'$HOME/$(id)'`},
		{`a\b\c`, `'a\b\c'`},
		{"semi;colon|pipe&bg", "'semi;colon|pipe&bg'"},
		{"`uname`", "'`uname`'"},
		{"glob*.txt", "'glob*.txt'"},
	}
	for _, tc := range cases {
		got, err := Quote(tc.in)
		if err != nil {
			t.Fatalf("Quote(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("Quote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{"line1\nline2", "cr\rhere", "nul\x00byte"} {
		if _, err := Quote(bad); err == nil {
			t.Errorf("Quote(%q) succeeded, want error", bad)
		}
	}

	got, err := ComposeCommand([]string{"go", "test", "-run", "A B'$x"})
	if err != nil {
		t.Fatal(err)
	}
	want := `bash -c '"$@"' -- go test -run 'A B'"'"'$x'`
	if got != want {
		t.Errorf("ComposeCommand(multi) = %q, want %q", got, want)
	}

	got, err = ComposeCommand([]string{"go version && go test ./..."})
	if err != nil {
		t.Fatal(err)
	}
	want = "bash -c 'go version && go test ./...'"
	if got != want {
		t.Errorf("ComposeCommand(single) = %q, want %q", got, want)
	}

	for _, bad := range [][]string{nil, {}, {"   "}, {"echo a\necho b"}, {"echo", "a\nb"}} {
		if _, err := ComposeCommand(bad); err == nil {
			t.Errorf("ComposeCommand(%q) succeeded, want error", bad)
		}
	}
}

func TestConfigPrecedenceAndNoDefaults(t *testing.T) {
	// Empty config must have no built-in host/path defaults.
	empty, err := LoadConfig(Overrides{}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	if empty.Host != "" || empty.RepoPath != "" || empty.WorkRoot != "" || empty.RunsRoot != "" || empty.InputsRoot != "" || empty.GitRemote != "" {
		t.Fatalf("expected empty defaults, got %+v", empty)
	}
	if err := empty.Validate("gate"); err == nil {
		t.Fatal("empty config must fail validation")
	}

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "cfg.json")
	fileCfg := Config{
		Host:       "from-file",
		RepoPath:   "/file/repo.git",
		WorkRoot:   "/file/wt",
		RunsRoot:   "/file/runs",
		InputsRoot: "/file/inputs",
		GitRemote:  "file-remote",
		Env:        map[string]string{"A": "fileA", "B": "fileB", "C": "fileC"},
		Width:      4,
	}
	raw, err := json.Marshal(fileCfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	envMap := map[string]string{
		"BGE_REMOTE_CONFIG":         cfgPath,
		"BGE_REMOTE_HOST":           "from-env",
		"BGE_REMOTE_WORK_ROOT":      "/env/wt",
		"BGE_REMOTE_WIDTH":          "12",
		"BGE_REMOTE_ENV":            `{"B":"envB","D":"envD"}`,
		"BGE_REMOTE_INPUT_PATTERNS": "alpha/**,beta/*",
	}
	lookup := func(k string) (string, bool) {
		v, ok := envMap[k]
		return v, ok
	}

	flagHost := "from-flag"
	flagWidth := 16
	got, err := LoadConfig(Overrides{
		Host:  &flagHost,
		Width: &flagWidth,
		Env:   map[string]string{"C": "flagC", "E": "flagE"},
	}, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != "from-flag" {
		t.Errorf("Host = %q, want from-flag", got.Host)
	}
	if got.WorkRoot != "/env/wt" {
		t.Errorf("WorkRoot = %q, want /env/wt", got.WorkRoot)
	}
	if got.RepoPath != "/file/repo.git" {
		t.Errorf("RepoPath = %q, want /file/repo.git", got.RepoPath)
	}
	if got.Width != 16 {
		t.Errorf("Width = %d, want 16", got.Width)
	}
	wantEnv := map[string]string{"A": "fileA", "B": "envB", "C": "flagC", "D": "envD", "E": "flagE"}
	if !reflect.DeepEqual(got.Env, wantEnv) {
		t.Errorf("Env = %v, want %v", got.Env, wantEnv)
	}
	wantPatterns := []string{"alpha/**", "beta/*"}
	if !reflect.DeepEqual(got.InputPatterns, wantPatterns) {
		t.Errorf("InputPatterns = %v, want %v", got.InputPatterns, wantPatterns)
	}
}

func TestValidationAndPathContainment(t *testing.T) {
	for _, good := range []string{"run1", "smoke_test-2.0", "A", "a.b.c"} {
		if err := ValidateName(good); err != nil {
			t.Errorf("ValidateName(%q) failed: %v", good, err)
		}
	}
	for _, bad := range []string{"", ".", "..", "../x", "a/b", "a..b", "-bad", "a b", "a;b", "a$b", "a\nb", strings.Repeat("x", 65)} {
		if err := ValidateName(bad); err == nil {
			t.Errorf("ValidateName(%q) succeeded, want error", bad)
		}
	}

	for _, good := range []string{"abcdef0", testSHA, strings.Repeat("a", 64)} {
		if err := ValidateSHA(good); err != nil {
			t.Errorf("ValidateSHA(%q) failed: %v", good, err)
		}
	}
	for _, bad := range []string{"", "abc123", "ABCDEF0", "zzzzzzz", "abcdef0;id", "-abc1234", "HEAD"} {
		if err := ValidateSHA(bad); err == nil {
			t.Errorf("ValidateSHA(%q) succeeded, want error", bad)
		}
	}

	for _, bad := range []string{"", "-exec", "a..b", "a b", "a;id", "a\nb"} {
		if err := ValidateCommitArg(bad); err == nil {
			t.Errorf("ValidateCommitArg(%q) succeeded, want error", bad)
		}
	}
	for _, good := range []string{"HEAD", "HEAD~1", "main", "feature/test", "01234567"} {
		if err := ValidateCommitArg(good); err != nil {
			t.Errorf("ValidateCommitArg(%q) failed: %v", good, err)
		}
	}

	for _, bad := range []string{"", "-oProxyCommand=id", "host;id", "host name", "host\nfoo"} {
		if err := ValidateHost(bad); err == nil {
			t.Errorf("ValidateHost(%q) succeeded, want error", bad)
		}
	}

	// Path containment.
	if _, err := ValidateRoot("workRoot", "/"); err == nil {
		t.Error("root '/' must be rejected")
	}
	if _, err := ValidateRoot("workRoot", "relative/path"); err == nil {
		t.Error("relative root must be rejected")
	}
	if _, err := ValidateRoot("workRoot", "/srv/ci/../other"); err == nil {
		t.Error("root with '..' must be rejected")
	}
	if _, err := ValidateRoot("workRoot", "/srv/ci/"); err == nil {
		t.Error("unclean trailing slash root must be rejected")
	}
	if got, err := ContainPath("workRoot", "/srv/ci/wt", "/srv/ci/wt/abc123"); err != nil || got != "/srv/ci/wt/abc123" {
		t.Errorf("ContainPath valid = (%q, %v)", got, err)
	}
	for _, bad := range []string{
		"/srv/ci/wt",
		"/srv/ci/wt2/abc",
		"/srv/ci/wt/../runs/x",
		"/etc/passwd",
		"wt/abc",
		"/srv/ci/wt\\abc",
	} {
		if _, err := ContainPath("workRoot", "/srv/ci/wt", bad); err == nil {
			t.Errorf("ContainPath(%q) succeeded, want error", bad)
		}
	}
}

func TestDenyListAndCollectInputs(t *testing.T) {
	denied := []string{
		".env",
		".env.local",
		"sub/.env.prod",
		"config/app.env",
		"keys/server.key",
		"certs/client.pem",
		"certs/store.p12",
		"ssh/id_rsa",
		"ssh/id_ed25519",
		"ssh/id_ed25519.pub",
		"aws/credentials",
		"foo/credentials.json",
		"service-account-dev.json",
		".git/config",
		"home/.ssh/config",
		"data/vassal/mod.bin",
	}
	for _, p := range denied {
		ok, _, err := IsDenied(p, []string{"**/vassal/**"})
		if err != nil {
			t.Fatalf("IsDenied(%q) err: %v", p, err)
		}
		if !ok {
			t.Errorf("IsDenied(%q) = false, want true", p)
		}
	}
	allowed := []string{
		"data/books/a.jsonl",
		"01_alpha/rules/book.pdf",
		"data/env_notes.txt",
		"data/keywords.json",
	}
	for _, p := range allowed {
		ok, pat, err := IsDenied(p, []string{"**/vassal/**"})
		if err != nil {
			t.Fatalf("IsDenied(%q) err: %v", p, err)
		}
		if ok {
			t.Errorf("IsDenied(%q) = true (pattern %q), want false", p, pat)
		}
	}

	root := t.TempDir()
	mustWrite := func(rel string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("data/books/top.jsonl")
	mustWrite("data/books/sub/entries.jsonl")
	mustWrite("data/books/.env.local")
	mustWrite("data/books/private.key")
	mustWrite("data/books/images/pic.png")
	mustWrite("01_sample/rules/manual.pdf")
	mustWrite("01_sample/rules/id_rsa")
	mustWrite("unrelated/keep_out.txt")

	files, err := CollectInputs(root, []string{"data/books/**", "[0-9][0-9]_*/rules/*"}, []string{"**/images/**"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"01_sample/rules/manual.pdf",
		"data/books/sub/entries.jsonl",
		"data/books/top.jsonl",
	}
	if !reflect.DeepEqual(files, want) {
		t.Errorf("CollectInputs = %v, want %v", files, want)
	}
	if _, err := CollectInputs(root, []string{"*"}, nil); err == nil {
		t.Error("expected error for overly broad pattern '*'")
	}
}

func TestGoldenScripts(t *testing.T) {
	cfg := testConfig()

	sh, err := BuildShellScript(cfg, []string{"uname", "-a"})
	if err != nil {
		t.Fatal(err)
	}
	check := func(script string, err error, lines ...string) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range lines {
			if !strings.Contains(script, line) {
				t.Errorf("missing %q in %s", line, script)
			}
		}
	}
	check(sh, err, "physical /srv/ci/wt", "mkdir -p -- /srv/ci/wt", `export PATH=/usr/local/bin:/opt/go/bin:"$PATH"`, "export GOMAXPROCS=8", `bash -c '"$@"' -- uname -a`)
	gate, err := BuildGateScript(cfg, testSHA, []string{"go version && go test ./..."})
	check(gate, err, "root=/srv/ci/wt", "sha="+testSHA, "repo=/srv/ci/repo.git", `git clone -q --no-checkout -- "$repo" "$run/src"`, `git checkout -q --detach "$sha" --`, `rm -rf -- "$run"`, "bash -c 'go version && go test ./...'")
	start, err := BuildStartScript(cfg, "job-1", testSHA, []string{"echo", "$BGE_OUT"})
	check(start, err, "run=/srv/ci/runs/job-1", `if ! mkdir -- "$run"`, "already exists", `nohup setsid bash "$run/job.sh" "$run" >/dev/null 2>&1 </dev/null &`, `'$BGE_OUT'`, "started job-1 at 0123456789ab pid")
	status, err := BuildStatusScript(cfg, "job-1")
	check(status, err, "run=/srv/ci/runs/job-1", `physical "$run"`, "exit 4")
	fetch, err := BuildFetchCommand(cfg, "job-1")
	check(fetch, err, "exit 5", `tar -C "$run" -cf - -- out log commit exit`)
	inputs, err := BuildInputsCommand(cfg)
	check(inputs, err, "inputs=/srv/ci/inputs", `physical "$inputs"`, `tar -C "$inputs" --unlink-first -xf - --`)
}

func TestParseStatus(t *testing.T) {
	fin := ParseStatus("job-1", "[remote] finished, exit 7\ncommit 0123456789ab, log 3 lines, out 12K\nline1\nline2\n")
	if fin.State != StateFinished || fin.ExitCode == nil || *fin.ExitCode != 7 || fin.Commit != "0123456789ab" || fin.LogLines != 3 || fin.OutSize != "12K" {
		t.Fatalf("unexpected finished status: %+v", fin)
	}
	if !reflect.DeepEqual(fin.Tail, []string{"line1", "line2"}) {
		t.Errorf("tail = %v", fin.Tail)
	}

	run := ParseStatus("job-2", "[remote] running, heartbeat 5 s ago\ncommit abcdef012345, log 10 lines, out 4K\nworking\n")
	if run.State != StateRunning || run.HeartbeatAgeSec == nil || *run.HeartbeatAgeSec != 5 {
		t.Fatalf("unexpected running status: %+v", run)
	}

	dead := ParseStatus("job-3", "[remote] dead without exit code\ncommit abcdef012345, log 0 lines, out 0\n")
	if dead.State != StateDead {
		t.Fatalf("unexpected dead status: %+v", dead)
	}

	miss := ParseStatus("job-4", "[remote] no such run\n")
	if miss.State != StateMissing {
		t.Fatalf("unexpected missing status: %+v", miss)
	}
}

func TestExtractFetchTarRejectsUnsafeEntries(t *testing.T) {
	for _, bad := range []string{"../escape", "/etc/passwd", "out/../../evil", "job.sh", "out\\file"} {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		_ = tw.WriteHeader(&tar.Header{Name: bad, Mode: 0o644, Size: 1})
		_, _ = tw.Write([]byte("x"))
		_ = tw.Close()
		if err := extractFetchTar(&buf, t.TempDir()); err == nil {
			t.Errorf("extractFetchTar(%q) succeeded, want error", bad)
		}
	}

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Name: "out/link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"})
	_ = tw.Close()
	if err := extractFetchTar(&buf, t.TempDir()); err == nil {
		t.Error("extractFetchTar accepted symlink, want error")
	}
}

func TestPackageHasNoProjectHostConstant(t *testing.T) {
	// Build the forbidden strings in pieces so this test can scan itself.
	host, root := "bge-"+"hts", "/root/"+"bge"
	err := filepath.WalkDir(".", func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if bytes.Contains(data, []byte(host)) || bytes.Contains(data, []byte(root)) {
			t.Errorf("%s contains a private host or path", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
