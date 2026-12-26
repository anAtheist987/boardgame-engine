package remote

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func put(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestConfigTrust(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config")
	reject := func(p string) {
		t.Helper()
		if _, err := LoadConfig(Overrides{ConfigFile: p}, func(string) (string, bool) { return "", false }); err == nil {
			t.Error("accepted unsafe config", p)
		}
	}
	put(t, cfg, `{"host":"local","typo":1}`)
	reject(cfg)
	put(t, cfg, "{} {}")
	reject(cfg)
	put(t, cfg, "{}")
	if err := os.Symlink(cfg, cfg+".link"); err == nil {
		reject(cfg + ".link")
	} else if runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(cfg, 0666); err != nil {
			t.Fatal(err)
		}
		reject(cfg)
	}
}

func TestProcessBoundary(t *testing.T) {
	r := New(testConfig(), "", nil, nil)
	for _, key := range []string{"GIT_SSH_COMMAND", "GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_DIR", "SSH_ASKPASS", "BASH_ENV", "LD_PRELOAD", "UNRELATED_VALUE"} {
		t.Setenv(key, "synthetic")
	}
	cmd := r.execCmd(t.Context(), "git", "status")
	for _, v := range cmd.Environ() {
		if strings.HasSuffix(v, "=synthetic") {
			t.Error("inherited", strings.SplitN(v, "=", 2)[0])
		}
	}
	args := r.sshArgs("bash -s")
	if !slices.Equal(args[len(args)-3:], []string{"--", r.Config.Host, "bash -s"}) {
		t.Error("ssh delimiter", args)
	}
	if ValidateGitRemote("-v") == nil || ValidateName("/run") == nil || ValidateEnvKey("bad-key") == nil {
		t.Error("unsafe identifier")
	}
	if _, err := ComposeCommand([]string{"-v"}); err == nil {
		t.Error("option as program")
	}
}

func archiveBytes(t *testing.T, names ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, n := range names {
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: 0600, Size: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("a")); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestFetchBoundaries(t *testing.T) {
	for _, name := range []string{"out/CON", "out/Lpt1.txt", "out/AUX.", "out/file:stream", "out/NUL.txt", "out/end ", "out/" + strings.Repeat("a", 256), "out/" + strings.Repeat("a/", 2048) + "x", "log/nested", "out//x"} {
		if _, err := validateFetchEntry(name); err == nil {
			t.Errorf("accepted %q", name[:min(len(name), 40)])
		}
	}
	for _, kind := range []byte{tar.TypeSymlink, tar.TypeLink, tar.TypeChar, tar.TypeBlock, tar.TypeFifo} {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		if err := tw.WriteHeader(&tar.Header{Name: "out/item", Typeflag: kind}); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if extractFetchTar(&b, t.TempDir()) == nil {
			t.Error("special file", kind)
		}
	}
	good := archiveBytes(t, "out/Item")
	if err := extractFetchTar(bytes.NewReader(good), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	for label, data := range map[string][]byte{"empty": nil, "short": good[:len(good)-1024], "trailing": append(slices.Clone(good), 1), "duplicate": archiveBytes(t, "out/x", "out/x"), "case": archiveBytes(t, "out/X", "out/x"), "parent": archiveBytes(t, "out/A/x", "out/a/y")} {
		if err := extractFetchTar(bytes.NewReader(data), t.TempDir()); err == nil {
			t.Error("accepted", label)
		}
	}
	dest := t.TempDir()
	put(t, filepath.Join(dest, "out", "Item"), "old")
	if err := extractFetchTar(bytes.NewReader(good), dest); err == nil {
		t.Error("overwrote existing file")
	}
	dest = t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(dest, "out")); err == nil && extractFetchTar(bytes.NewReader(good), dest) == nil {
		t.Error("followed destination link")
	}
}

type mutateWriter struct{ change func() }

func (w *mutateWriter) Write(p []byte) (int, error) {
	if w.change != nil {
		w.change()
		w.change = nil
	}
	return len(p), nil
}

func TestInputSnapshot(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"data/.EnVbackup", "data/Api_ToKeN.json", "data/.token", "data/.GiT/config", "data/id_ed25519_sk", "data/private.KEY", "data/.env.local/sub", "data/good"} {
		put(t, filepath.Join(dir, name), "abc")
	}
	if err := os.Link(filepath.Join(dir, "data", "private.KEY"), filepath.Join(dir, "data", "alias")); err != nil {
		t.Fatal(err)
	}
	got, err := CollectInputs(dir, []string{"data/**"}, nil)
	if err != nil || !slices.Equal(got, []string{"data/good"}) {
		t.Errorf("collected %q %v", got, err)
	}
	if _, err := CollectInputs(dir, []string{"**/*.txt"}, nil); err == nil {
		t.Error("unbounded pattern")
	}
	p := filepath.Join(dir, "data", "good")
	w := &mutateWriter{func() {
		put(t, p, "xyz")
		when := time.Unix(12345, 0)
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
	}}
	if err := writeInputsTar(w, dir, []string{"data/good"}); err == nil {
		t.Error("accepted mutation")
	}
	outside := t.TempDir()
	put(t, filepath.Join(outside, "item"), "fixture")
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err == nil {
		if err := writeInputsTar(io.Discard, dir, []string{"link/item"}); err == nil {
			t.Error("followed replaced parent")
		}
	}
	if err := os.Symlink(filepath.Join(dir, "data", ".GiT"), filepath.Join(dir, "alias")); err == nil {
		if err := writeInputsTar(io.Discard, dir, []string{"alias/config"}); err == nil {
			t.Error("followed internal link")
		}
	}
}

// A broken connection may close either before a header, at a block boundary,
// or after sending valid data. Never publish evidence before ssh succeeds.
func TestFetchConnection(t *testing.T) {
	bin := buildFakeBinary(t, "cut", `package main
 import("archive/tar";"os";"strings")
 func main(){
 s:=strings.Join(os.Args," ")
 if strings.Contains(s,"missing"){os.Exit(4)}
 if strings.Contains(s,"endless"){for{if _,err:=os.Stdout.Write(make([]byte,8192));err!=nil{return}}}
 tw:=tar.NewWriter(os.Stdout)
 tw.WriteHeader(&tar.Header{Name:"out/result",Size:512})
 tw.Write(make([]byte,512))
 if strings.Contains(s,"incomplete"){tw.Close();return}
 if strings.Contains(s,"dropped"){tw.Close();os.Exit(255)}
 }`)
	c := testConfig()
	c.SSHBinary = bin
	r := New(c, "", io.Discard, io.Discard)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if code, _ := r.Fetch(ctx, "endless", filepath.Join(t.TempDir(), "blocked")); code == 0 || ctx.Err() != nil {
		t.Error("failed to stop endless stream promptly")
	}
	for name, want := range map[string]int{"missing": 4, "dropped": 255, "truncated": 1, "incomplete": 1} {
		dest := filepath.Join(t.TempDir(), "fetched")
		rc, _ := r.Fetch(t.Context(), name, dest)
		if rc != want {
			t.Errorf("%s code %d", name, rc)
		}
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Errorf("published %s", name)
		}
	}
}
func TestArchiveLimits(t *testing.T) {
	b := archiveBytes(t, "out/one", "out/two")
	for _, tc := range []struct {
		size  int64
		count int
		ok    bool
	}{{int64(len(b)), 3, true}, {int64(len(b)) - 1, 3, false}, {1024, 3, false}, {1 << 20, 2, false}} {
		err := extractLimited(bytes.NewReader(b), t.TempDir(), tc.size, tc.count)
		if (err == nil) != tc.ok {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
