package judge

var emptyDraws = hash([]byte("[]"))

// evaluate binds an ordinary write's label to the chosen preview's first
// stop. private also requires the matching write exchange for no stop.
// Prepare compares visible stops before success, and every Draw crosses
// a random boundary before recording any attempts. A script lacks that
// preview check. Draws is a balance, never a count of attempts.
func derivedEmpty(write *row) bool {
	return write.Kind == "write" && write.Label == ""
}

func drawPair(write, pair *row) bool {
	if write == nil || pair.A != pair.B || !digest(pair.A) {
		return false
	}
	if derivedEmpty(write) {
		return pair.A == emptyDraws
	}
	// A first random stop guarantees at least one attempt, but cannot
	// identify its digest. A hidden or handoff stop permits either case.
	return write.Kind != "write" || write.Label != "random" || pair.A != emptyDraws
}
