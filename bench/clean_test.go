package bench

import "testing"

func TestCleanObservation(t *testing.T) {
	good := observation{IndexHit: true, VerifiedPrefixSeq: 5001, RestoredSeq: 5001, AppendSyncs: 1}
	if !good.clean(true, 5000) || good.clean(false, 5000) || good.valid(true, true, 5000) {
		t.Fatal("wrong path")
	}
	for _, change := range []func(*observation){
		func(o *observation) { o.OpenSyncs++ },
		func(o *observation) { o.AppendSyncs-- },
		func(o *observation) { o.RestoredSeq-- },
		func(o *observation) { o.VerifiedPrefixSeq-- },
		func(o *observation) { o.IndexHit = false },
		func(o *observation) { o.FullLines++ },
		func(o *observation) { o.Replayed++ },
	} {
		x := good
		change(&x)
		if x.clean(true, 5000) {
			t.Fatal("false clean observation")
		}
	}
}
