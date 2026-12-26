package bench

import (
	"bge.invalid/engine/unstable/client"
	"bge.invalid/engine/unstable/host"
	"bge.invalid/engine/unstable/transport"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func Main(cat Catalog, reg Registry) {
	defer func() {
		if e := recover(); e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
	}()
	if len(os.Args) == 4 && (os.Args[1] == "cold" || os.Args[1] == "cli" || os.Args[1] == "persistent" || os.Args[1] == "warm-cli") {
		inv, code := client.Parse([]string{os.Args[3], "--json-stdin"}, os.Stdin)
		require(code == "", "parse failed")
		q := inv.Request
		if os.Args[1] == "persistent" || os.Args[1] == "warm-cli" {
			warm(cat, os.Args[2], os.Args[1], q)
			return
		}
		if os.Args[1] == "cli" {
			r := transport.RoundTrip(ctx, q)
			success(q, r)
			require(client.Write(os.Stdout, r, false) == 0, "write failed")
			return
		}
		s, err := host.Open(ctx, os.Args[2], cat()...)
		check(err)
		if q.Cmd == "new" {
			var seed [32]byte
			for i := range seed {
				seed[i] = 1
			}
			any(s).(tagged).TestSetup(&seed, "")
		}
		r := grant(s, q)(ctx, q)
		success(q, r)
		require(client.Write(os.Stdout, r, false) == 0, "write failed")
		check(s.Close())
		saveTimes()
		return
	}
	title := flag.String("title", "demo", "registered recipe")
	depth := flag.Int("depth", 0, "number of decisions before the call")
	dir := flag.String("prepare", "", "create a fresh private fixture directory")
	head := flag.Bool("head", false, "save at head instead of one before")
	profile := flag.String("deep-profile", "", "profile disposable depth 5000 on Linux tmpfs")
	match := flag.String("profile-match", "", "match ID for temporary RAM journal")
	var a Series
	shutdown := flag.Bool("shutdown", false, "measure disposable clean closes at creation, cadence and -fixture depth 5000")
	record := flag.String("record", "", "serial instrumented sample set: matrix, absent or stream")
	trace := flag.Bool("trace", false, "compare diagnostic binaries and write exclusive phase intervals")
	flag.StringVar(&a.Fixture, "fixture", "", "frozen directory from -prepare")
	flag.StringVar(&a.Out, "out", os.Getenv("BGE_OUT"), "output directory")
	flag.StringVar(&a.Operation, "op", "", "one operation (default all)")
	flag.StringVar(&a.Subjects[0].Exe, "base", "", "baseline executable")
	flag.StringVar(&a.Subjects[1].Exe, "next", "", "candidate executable")
	flag.StringVar(&a.Subjects[0].Pin, "base-pin", "", "baseline revision")
	flag.StringVar(&a.Subjects[1].Pin, "next-pin", "", "candidate revision")
	flag.IntVar(&a.N, "n", 20, "pairs per path")
	flag.IntVar(&a.Absent, "absent", 20, "pairs without derived cache")
	flag.BoolVar(&a.ColdOnly, "cold-only", false, "skip warm cells")
	flag.BoolVar(&a.PersistentOnly, "persistent-only", false, "measure service and persistent only")
	flag.BoolVar(&a.CleanNext, "clean-next", false, "prime candidate clean close and require a verified head with zero open syncs")
	flag.BoolVar(&a.RAM, "ram", false, "use /dev/shm and Linux memfd for the journal")
	flag.BoolVar(&a.Deep, "deep", false, "cold paths and persistent commit only")
	flag.BoolVar(&a.AbsentOnly, "absent-only", false, "run only absent shard")
	flag.BoolVar(&a.Resume, "resume", false, "skip complete cells with identical inputs")
	flag.Parse()
	if *record != "" {
		a.record(cat, reg[*title], *title, *record)
		return
	}
	if *shutdown {
		a.shutdown(cat, reg[*title], *title)
		return
	}
	if a.Fixture != "" {
		if *trace {
			a.trace()
			return
		}
		a.Run()
		return
	}
	require(*dir != "" && *depth >= 0 && reg[*title].Play != nil, "need -prepare and valid title/depth")
	abs, err := filepath.Abs(*dir)
	check(err)
	buildHistory(abs, cat, reg[*title], *depth, *head, *profile, *match)
}
