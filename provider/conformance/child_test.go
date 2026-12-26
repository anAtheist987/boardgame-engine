package conformance

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"bge.invalid/engine/examples/demo"
	k "bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/provider/examples"
	"bge.invalid/engine/provider/proto"
	"bge.invalid/engine/provider/remote"
	"bge.invalid/engine/provider/serve"
	"bge.invalid/engine/wire"
)

const canary = "PRIVATE_CANARY_X9"

func info() serve.Info {
	f := demo.Factory()
	return serve.Info{Version: 1, Versions: f.Versions, Privacy: f.Privacy}
}

func childSpec(mode, path string) remote.Spec {
	return spec(os.Args[0], "child", mode, path)
}

func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == "child" {
		child(os.Args[2], os.Args[3])
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func child(mode, path string) {
	var game k.Provider[string] = examples.Demo{}
	switch mode {
	case "parent":
		f, err := remote.Open(childSpec("linger", path))
		if err != nil {
			os.Exit(2)
		}
		runtime.KeepAlive(f)
		os.Exit(0) // simulate abrupt host death with an active factory
	case "draw", "boundary", "all", "ignore":
		game = barrier{mode: mode}
	case "record":
		if _, inherited := os.LookupEnv("BGE_PROVIDER_TEST_CANARY"); inherited {
			os.Exit(2)
		}
		f, err := os.Create(path)
		if err != nil {
			os.Exit(2)
		}
		defer f.Close()
		if serve.Serve(game, info(), io.TeeReader(os.Stdin, f), io.MultiWriter(f, os.Stdout)) != nil {
			os.Exit(2)
		}
		return
	case "probe":
		game = &probe{}
	default:
		pid, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
		if err != nil {
			os.Exit(2)
		}
		pos, err := pid.Seek(0, io.SeekEnd)
		if err != nil {
			os.Exit(2)
		}
		fmt.Fprintln(pid, os.Getpid())
		pid.Close()
		switch mode {
		case "counted-probe":
			game = &probe{}
		case "live-only":
			game = &probe{changed: pos != 0, alternate: true}
		case "after-emit":
			g := &probe{}
			if pos == 0 {
				g.failAfter = path + ".ack"
			}
			game = g
		case "projection":
			if pos == 0 {
				game = forbiddenProjection{}
			}
		case "diverge":
			if pos == 0 {
				game = divergent{}
			}
		default:
			if pos == 0 {
				scripted(mode)
				return
			}
		}
		if mode == "repin" {
			changed := info()
			changed.Versions.Data = "different"
			_ = serve.Serve(game, changed, os.Stdin, os.Stdout)
			return
		}
	}
	if serve.Serve(game, info(), os.Stdin, os.Stdout) != nil {
		os.Exit(2)
	}
}

func scripted(mode string) {
	r := bufio.NewReader(os.Stdin)
	read := func() {
		if _, err := r.ReadBytes('\n'); err != nil {
			os.Exit(3)
		}
	}
	read()
	b, _ := wire.Canonical(info())
	fmt.Printf("{\"id\":1,\"ok\":true,\"ret\":%s}\n", b)
	if mode == "linger" {
		// Do not read EOF. Only job termination should end the process.
		time.Sleep(10 * time.Second)
		return
	}
	read()
	const ok = `{"id":2,"ok":true,"ret":{}}`
	switch mode {
	case "exit":
		return
	case "truncated":
		fmt.Print(ok)
	case "extra":
		fmt.Println(`{"id":2,"ok":true,"ret":{"note":true}}`)
	case "duplicate":
		fmt.Println(`{"id":2,"ok":true,"ret":{},"\u0069d":2}`)
	case "wrong-id":
		fmt.Println(`{"id":1,"ok":true,"ret":{}}`)
	case "wrong-cb":
		fmt.Println(`{"cb":2,"parent":2,"call":"read","args":{}}`)
	case "stopped":
		fmt.Println(`{"id":2,"ok":false,"stopped":true}`)
	case "oversize":
		chunk := bytes.Repeat([]byte{'x'}, 1<<16)
		for range 10 * proto.MaxBytes / len(chunk) {
			if _, err := os.Stdout.Write(chunk); err != nil {
				return
			}
		}
		fmt.Println()
	case "stderr", "fault", "repin":
		if mode == "stderr" {
			fmt.Fprint(os.Stderr, strings.Repeat(canary, 1<<19))
		}
		fmt.Printf("{\"id\":2,\"ok\":false,\"fault\":%q}\n", canary)
	case "hang":
		time.Sleep(time.Minute)
	default:
		fmt.Println(`{"cb":1,"parent":2,"call":"emit","args":{"fact":{"kind":"genesis","ver":1,"body":{},"ruleRef":["DEMO:rules#1"],"audience":[]}}}`)
		read()
		switch mode {
		case "callback-outside":
			fmt.Println(`{"cb":2,"parent":2,"call":"read","args":{}}`)
		case "nested-hang":
			time.Sleep(time.Minute)
		case "noncanonical":
			fmt.Println(`{"id":3,"ok":true,"ret":{"state":{"ver":1,"position":"play"}}}`)
		case "mutated-read":
			fmt.Println(`{"id":3,"ok":true,"ret":{"state":{"position":"play","ver":1}}}`)
			read()
			fmt.Println(`{"cb":2,"parent":2,"call":"read","args":{"state":{"position":"terminal","ver":1}}}`)
		default:
			panic("unknown script")
		}
	}
	// If a receiver silently accepted a broken packet, a second response
	// cannot make this look like a successful restart.
}

type divergent struct{ examples.Demo }

type readAfterEmit struct{ examples.Demo }

func (g readAfterEmit) Setup(tx *k.Tx[string], c wire.Config) error {
	_ = tx.Read()
	if err := g.Demo.Setup(tx, c); err != nil {
		return err
	}
	_ = tx.Read()
	return nil
}

func (divergent) Reduce(p string, f k.Fact) (string, error) { return "terminal", nil }

// Extend DEMO exclusively in this test process to exercise non-DEMO Tx
// operations and the kernel's preview/settlement/replay invariants.
type barrier struct {
	examples.Demo
	mode string
}

func (g barrier) Setup(t *k.Tx[string], cfg wire.Config) error {
	if t.Read() != "" {
		panic("initial read")
	}
	if err := g.Demo.Setup(t, cfg); err != nil {
		return err
	}
	if t.Read() != "play" {
		panic("read after emit")
	}
	return nil
}
func (g barrier) Decisions(p, s string) ([]k.Decision, error) {
	ds, err := g.Demo.Decisions(p, s)
	if len(ds) > 0 && g.mode == "all" {
		w, _ := k.Open("all", []string{"A"})
		ds[0].Window = &w
		ds[0].Join = "all"
	}
	return ds, err
}
func (g barrier) Status(p, s string) (k.Status, error) {
	v, err := g.Demo.Status(p, s)
	v.Shared = "shared"
	return v, err
}
func (g barrier) Apply(t *k.Tx[string], seat, key string, a wire.Action) error {
	refs := wire.Refs{"DEMO:rules#1"}
	switch g.mode {
	case "draw", "ignore":
		n, err := t.Draw(9, refs)
		if err != nil {
			if g.mode == "ignore" {
				return nil
			}
			return fmt.Errorf("draw: %w", err)
		}
		if n >= 9 {
			panic("bad draw")
		}
	case "boundary":
		if err := t.Boundary(wire.Stop{Reason: "hidden", RuleRef: refs}); err != nil {
			return err
		}
	case "all":
		w, err := t.Join(false)
		if err != nil {
			return err
		}
		if len(w.Sealed) != 1 || w.Sealed[0] != seat {
			panic("bad join")
		}
	}
	return g.Demo.Apply(t, seat, key, a)
}
