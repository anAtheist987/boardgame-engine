package replay

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bge.invalid/engine/kernel/wire"
)

func file(t *testing.T, content string) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "sample.json")
	if err := os.WriteFile(name, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestOfflineArgs(t *testing.T) {
	var out bytes.Buffer
	for _, args := range [][]string{{"--replay", "--help"}, {"--replay", "missing.json", "--help"}} {
		out.Reset()
		if Run(t.Context(), args, &out) != 0 || !strings.Contains(out.String(), "--replay FILE") {
			t.Fatal("missing local help")
		}
	}
	name := file(t, sample(demo(t)))
	for _, args := range [][]string{
		nil, {"--replay"}, {"--replay", ""}, {"--replay", "--listen"}, {"--listen", "127.0.0.1:0"},
		{"--replay", name, "--store", "dir"}, {"--endpoint", "local", "--replay", name},
		{"--replay", name, "--replay", name},
		{"--listen", "127.0.0.1:0", "--replay", name, "--listen", "127.0.0.1:1"},
		{"--replay", name, "--listen", "0.0.0.0:0"}, {"--replay", name, "--listen", "[::]:0"},
		{"--replay", name, "--listen", "localhost:0"}, {"--replay", name, "--listen", "127.0.0.1:65536"},
		{"--replay", name, "--listen", "[::1%zone]:0"}, {"--replay", name, "--listen", ":0"},
		{"--replay", name, "--seat", "B"}, {"--replay", name, "extra"},
		{"--replay", t.TempDir()}, {"--replay", name + ".missing"}, {"--replay", file(t, "invalid")},
		{"--replay", file(t, sample(demo(t))+strings.Repeat(" ", maxBytes))},
	} {
		out.Reset()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		exit := Run(ctx, args, &out)
		cancel()
		if exit != wire.ExitUsage || out.Len() != 0 {
			t.Errorf("bad arguments %q returned exit %d, %d output bytes", args, exit, out.Len())
		}
	}
	if _, addr, ok := arguments([]string{"--listen", "[::1]:0", "--replay", name}); !ok || !addr.Addr().IsLoopback() {
		t.Fatal("IPv6 loopback")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	out.Reset()
	if Run(ctx, []string{"--replay", name}, &out) != 0 || out.Len() != 0 {
		t.Fatal("advertised a canceled listener")
	}
}

type announce chan string

func (out announce) Write(p []byte) (int, error) {
	out <- string(p)
	return len(p), nil
}

func TestLoopback(t *testing.T) {
	frames := demo(t)
	src := sample(frames)
	name := file(t, src)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	urls := make(announce, 2)
	done := make(chan int, 1)
	go func() { done <- Run(ctx, []string{"--replay", name, "--listen", "127.0.0.1:0"}, urls) }()
	var base string
	select {
	case line := <-urls:
		base = strings.TrimSuffix(line, "\n")
		addr, err := netip.ParseAddrPort(strings.TrimPrefix(base, "http://"))
		if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 || line != "http://"+addr.String()+"\n" {
			t.Fatal("expected one loopback URL with newline")
		}
	case code := <-done:
		t.Fatalf("early exit %d", code)
	case <-time.After(5 * time.Second):
		t.Fatal("no URL")
	}

	// No subsequent request should re-open the input or resolve another file.
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	client := http.Client{Transport: &http.Transport{}, Timeout: 3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	check := func(method, target, host string, origins []string, status int, want string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, base+target, nil)
		if err != nil {
			t.Fatal(err)
		}
		if host != "" {
			req.Host = host
		}
		req.Header["Origin"] = origins
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status || string(b) != want {
			t.Fatalf("%s %s returned status %d, %d bytes, err %v", method, target, resp.StatusCode, len(b), err)
		}
		if resp.Header.Get("Access-Control-Allow-Origin") != "" || resp.Header.Get("Cache-Control") != "no-store" ||
			resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Cross-Origin-Resource-Policy") != "same-origin" ||
			!strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
			t.Fatal("unexpected headers")
		}
	}
	canonical := func(input string) string {
		b, err := wire.CanonicalJSON([]byte(input))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	check("GET", "/", "", nil, 200, `{"frameCount":5,"game":"DEMO","match":"m1","privacy":"certified","scope":"terminal","seat":"A","v":1}`)
	check("GET", "/fixture", "", []string{base}, 200, canonical(src))
	check("GET", "/frames/0", "", nil, 200, canonical(frames[0]))
	check("GET", "/frames/4", "", nil, 200, canonical(frames[4]))
	for _, target := range []string{"/frames", "/frames/", "/frames/-1", "/frames/00", "/frames/+1", "/frames/5", "/frames/9999999999999999999999", "/frames/0/", "/frames/%30", "/frames/../fixture", "//fixture", "/%2e%2e/fixture", "/fixture?", "/fixture?seat=B", "/?file=sample.json", "/debug/pprof/"} {
		check("GET", target, "", nil, 404, "")
	}
	for _, method := range []string{"POST", "PUT", "DELETE", "HEAD", "OPTIONS"} {
		check(method, "/fixture", "", nil, 405, "")
	}
	check("GET", "/fixture", "example.invalid", nil, 403, "")
	for _, origins := range [][]string{{"null"}, {""}, {"https://example.invalid"}, {base, base}, {base + "/"}} {
		check("GET", "/fixture", "", origins, 403, "")
	}

	cancel()
	select {
	case code := <-done:
		if code != wire.ExitOK || len(urls) != 0 {
			t.Fatal("unclean shutdown")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown timed out")
	}
	if c, err := net.DialTimeout("tcp", strings.TrimPrefix(base, "http://"), time.Second); err == nil {
		c.Close()
		t.Fatal("listener still accepting")
	}
}
