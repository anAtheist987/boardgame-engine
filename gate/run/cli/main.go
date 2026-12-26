// Package cli controls a local worker. Output is lifecycle JSON only.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"bge.invalid/engine/gate/run"
)

var usage = errors.New("invalid invocation")

// Main runs the gaterun command on the process arguments and streams.
func Main() {
	if err := invoke(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "gaterun: refused or failed")
		os.Exit(1)
	}
}

func emit(v any, err error) error {
	if err == nil {
		return json.NewEncoder(os.Stdout).Encode(v)
	}
	return err
}

func invoke(a []string) error {
	if len(a) < 2 {
		return usage
	}
	dir := a[1]
	switch a[0] {
	case "work-window":
		if len(a) == 5 {
			from, e := strconv.Atoi(a[3])
			limit, f := strconv.Atoi(a[4])
			if e == nil && f == nil {
				return run.WorkWindow(context.Background(), dir, a[2], from, limit)
			}
		}
	case "work":
		if len(a) == 3 {
			return run.Work(context.Background(), dir, a[2])
		}
	case "guard":
		return guard(a[1:])
	case "start":
		var p run.Plan
		if len(a) == 3 {
			data, err := os.ReadFile(a[2])
			if err != nil {
				return err
			}
			dec := json.NewDecoder(bytes.NewReader(data))
			dec.DisallowUnknownFields()
			if dec.Decode(&p) != nil || dec.Decode(new(any)) != io.EOF {
				return usage
			}
		} else if (len(a) == 5 || len(a) == 6 && a[5] == "--hold") && a[2] == "--dummy" {
			n, err := strconv.Atoi(a[3])
			if err != nil || n < 1 || n > 10000 {
				return usage
			}
			d, err := time.ParseDuration(a[4])
			if err != nil || d < 0 || d > time.Hour {
				return usage
			}
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			p.ID = "dummy"
			for i := 0; i < n; i++ {
				id := strconv.Itoa(i)
				p.Units = append(p.Units, run.Unit{ID: id, Argv: []string{exe, "dummy", d.String(), id}, Timeout: d + 30*time.Second})
			}
		} else {
			return usage
		}
		if err := run.Start(dir, p, run.Options{}); err != nil {
			return err
		}
		if err := emit(run.Status(dir)); err != nil {
			return err
		}
		if len(a) == 6 {
			time.Sleep(5 * time.Minute)
		}
		return nil
	case "dummy":
		if len(a) == 3 {
			d, err := time.ParseDuration(a[1])
			if err != nil {
				return err
			}
			time.Sleep(d)
			// Synthetic evidence goes only to the worker's private output handle.
			if os.Getenv("GATERUN_STOP") == "" {
				return usage
			}
			_, err = fmt.Fprintln(os.Stdout, a[2])
			return err
		}
	case "status":
		if len(a) == 2 {
			return emit(run.Status(dir))
		}
	case "verify":
		if len(a) == 2 {
			return emit(run.Verify(dir))
		}
	case "stop":
		if len(a) == 3 {
			wait, err := time.ParseDuration(a[2])
			if err != nil || wait < 0 {
				return usage
			}
			r, err := run.Stop(dir, wait)
			if e := emit(r, nil); e != nil {
				return e
			}
			return err
		}
	case "kill":
		if len(a) == 2 {
			return run.Kill(dir)
		}
	case "clear":
		if len(a) == 3 {
			return emit(run.Clear(dir, a[2]))
		}
	}
	return usage
}
