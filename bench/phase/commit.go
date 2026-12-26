package phase

// CommitTimes is for a single serial host only. CacheFlush is nested in
// Checkpoint. MarkerRead and MarkerSave belong to open and close.
type CommitTimes struct {
	Prepare, Append, Write, Flush, Invalidate, Publish            int64
	Checkpoint, CacheFlush, MarkerRead, MarkerSave, Recover, Read int64
	Saves, Syncs                                                  int
}

var Times CommitTimes

func Time(dst *int64) func() {
	t := Now()
	return func() { *dst += Now() - t }
}
