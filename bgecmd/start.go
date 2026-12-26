package bgecmd

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/host"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/unstable/client"
	"bge.invalid/engine/unstable/client/messages"
	"bge.invalid/engine/wire"
)

// Starter runs one trusted local title in the current process.
type Starter func(context.Context, client.Output, io.Reader, io.Writer) int

// The trusted local host shares this PID. No child,
// listener, environment mutation or seat file survives an interruption.
func (opts Options) startDemo(ctx context.Context, o client.Output, in io.Reader, out io.Writer) (exit int) {
	fault := func() int { return o.Write(out, wire.Failure("STORE_FAULT"), "STORE_FAULT.demo") }
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return fault()
	}
	dir := filepath.Join(home, ".bge", "demo")
	opening, cancel := context.WithTimeout(ctx, 3*time.Second)
	server, err := host.Open(opening, host.Config{Dir: dir, Games: plugin.Compose(demo.Game())})
	cancel()
	if err != nil {
		return fault()
	}
	ready := false
	defer func() {
		if server.Close() != nil {
			exit = fault()
			return
		}
		if ready {
			fmt.Fprintln(out, messages.Line(o.Lang, "DEMO.leave"))
		}
	}()
	// Profiles created before Play again used the fixed name "demo".
	// Publish a new current name only after the host has committed creation.
	const seat = "A"
	current := filepath.Join(dir, "current")
	match := "demo"
	data, err := os.ReadFile(current)
	if err == nil {
		match = string(data)
		if !strings.HasPrefix(match, "demo.") || !wire.ValidID(match) {
			return fault()
		}
	} else if !os.IsNotExist(err) {
		return fault()
	}
	reader := bufio.NewReaderSize(in, wire.MaxRequestBytes+2)
	for fresh := false; ctx.Err() == nil; fresh = true {
		if fresh {
			match = "demo." + rand.Text()
		}
		grant, code := server.Grant(host.Binding{Match: match, Seat: seat, Role: host.Principal, Create: true}, 8*time.Hour)
		if code != "" {
			return o.Write(out, wire.Failure(code), "")
		}
		r := grant.Do(ctx, wire.Request{V: wire.Version, Cmd: "new", Match: match, Seat: seat, CommandID: "demo_creation_v1", Game: "DEMO",
			Config: &wire.Config{Scenario: "single", Seats: []string{seat}, Variants: wire.Fields{}}})
		if !r.OK {
			return o.Write(out, r, "")
		}
		if fresh {
			if !publishDemo(dir, current, match) {
				return fault()
			}
			fmt.Fprintln(out, messages.Line(o.Lang, "DEMO.fresh"))
		} else if r.Replayed {
			fmt.Fprintln(out, messages.Line(o.Lang, "DEMO.resume"))
		} else {
			fmt.Fprintln(out, o.DemoIntro())
			opts.showOtherTitles(o, out)
		}
		ready = true
		result, again := o.PlayLocal(ctx, match, seat, reader, out, grant.Do, !fresh && !r.Replayed)
		server.Revoke(grant)
		if ctx.Err() != nil {
			return wire.ExitOK
		}
		if result != wire.ExitOK || !again {
			return result
		}
	}
	return wire.ExitOK
}

func publishDemo(dir, path, match string) bool {
	f, err := os.CreateTemp(dir, ".current-")
	if err != nil {
		return false
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(match)
	if err == nil {
		err = f.Sync()
	}
	return f.Close() == nil && err == nil && os.Rename(f.Name(), path) == nil
}

func (opts Options) showOtherTitles(o client.Output, out io.Writer) {
	// Only advertise a title with an installed starter. A hosted scenario
	// has a different entry point and is not a complete solo game.
	var other []string
	for title, fn := range opts.Starters {
		if title != "demo" && fn != nil {
			other = append(other, title)
		}
	}
	slices.Sort(other)
	if len(other) > 0 {
		game := other[0]
		title := game
		if opts.Catalog != nil {
			if name := opts.Catalog.Names(game, o.Lang, false)[game]; name != "" {
				title = name
			}
		}
		fmt.Fprintln(out, messages.Line(o.Lang, "DEMO.next", "{title}", title, "{game}", game))
	} else if opts.Catalog != nil && opts.Catalog.HasScenario(installedRoot()) {
		fmt.Fprintln(out, opts.Catalog.Line(o.Lang, "DEMO.scenario"))
	}
}
