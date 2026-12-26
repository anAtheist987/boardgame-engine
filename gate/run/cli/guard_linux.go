package cli

import "bge.invalid/engine/gate/run"

func guard(args []string) error { return run.Guard(args) }
