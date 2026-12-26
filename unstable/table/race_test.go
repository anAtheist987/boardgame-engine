package table_test

import (
	"sync"
	"testing"
	"time"

	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/kernel/wire"
)

func TestExpiryDuringPreparation(t *testing.T) {
	for _, game := range []bool{true, false} {
		store := new(storage)
		instant := time.Unix(100, 0)
		now := func() time.Time {
			instant = instant.Add(time.Second)
			return instant
		}
		s, err := table.Open(table.Config{Match: "m", Store: store, Now: now})
		if err != nil {
			t.Fatal(err)
		}
		p, code := s.GrantLocked(table.Binding{Match: "m", Seat: "A", Role: table.Principal}, 2*time.Second)
		check(t, code, "")
		// Valid on the first check, expired at the final check.
		if game {
			check(t, s.AdmitLocked(p, move("move"), decision("forced")), "NOT_YOURS")
		} else {
			reject(t, s.HandleLocked(p, req("activity", 1), wire.Response{Rev: 9}), "NOT_YOURS")
		}
		retired(t, p, true)
		if store.syncs != 0 {
			t.Fatal("expired binding reached durability")
		}
	}
}

// The mutex stands in for H's match lock. A request can wait in a queue
// with valid upstream credentials, but can never carry a cached decision.
func TestQueuedDelegateLosesAuthority(t *testing.T) {
	for _, op := range []string{"activity", "configure", "revoke", "operator", "expiry"} {
		t.Run(op, func(t *testing.T) {
			f := setup(t)
			f.enable(t, config(1, "L0"))
			g := f.driver(t)
			check(t, f.ChannelsLocked([]wire.Channel{room("room", "public", "w", "A")}), "")
			r := move("bid")
			w := wire.Request{V: 1, Cmd: "wait", Match: "m", Seat: "A", Timeout: 1000}
			var mu sync.Mutex
			queued := make(chan struct{})
			advance := make(chan struct{})
			result := make(chan string, 4)
			go func() {
				mu.Lock()
				result <- f.AuthorizeLocked(g, r)
				result <- f.AuthorizeLocked(g, w)
				mu.Unlock()
				close(queued)
				<-advance
				mu.Lock()
				defer mu.Unlock()
				result <- f.AdmitLocked(g, r, decision("operational"))
				result <- f.AuthorizeLocked(g, w)
			}()
			<-queued
			check(t, <-result, "")
			check(t, <-result, "")
			mu.Lock()
			close(advance)
			switch op {
			case "operator":
				f.RevokeLocked(g)
			case "expiry":
				f.clock = f.clock.Add(time.Hour)
			case "configure":
				must(t, f.call(f.p, config(2, "L0")))
			default:
				must(t, f.call(f.p, req(op, 2)))
			}
			mu.Unlock()
			check(t, <-result, "NOT_YOURS")
			check(t, <-result, "NOT_YOURS")
			mu.Lock()
			reject(t, f.call(g, send(3, "room", "w")), "NOT_YOURS")
			mu.Unlock()
			retired(t, g, true)
		})
	}
}

// Hold the store at its sync boundary. A takeover queued now must run
// after the accepted delivery and cannot retract it. No ack is available
// to the caller and no grant retires until sync is confirmed.
func TestDeliveryInFlightThenTakeover(t *testing.T) {
	f := setup(t)
	f.enable(t, config(1, "L0"))
	g := f.driver(t)
	check(t, f.ChannelsLocked([]wire.Channel{room("room", "public", "w", "A")}), "")
	entered, release := make(chan struct{}), make(chan struct{})
	f.store.gate = func() {
		close(entered)
		<-release
		f.store.gate = nil
	}
	var mu sync.Mutex
	start := func(grant *table.Grant, r wire.Request) <-chan wire.Response {
		response := make(chan wire.Response, 1)
		waiting := make(chan struct{})
		go func() {
			close(waiting)
			mu.Lock()
			defer mu.Unlock()
			response <- f.call(grant, r)
		}()
		<-waiting
		return response
	}
	r := send(2, "room", "w")
	sent := start(g, r)
	<-entered
	takeover := start(f.p, req("activity", 3))
	select {
	case <-sent:
		t.Fatal("early send ack")
	case <-takeover:
		t.Fatal("takeover crossed match lock")
	default:
	}
	retired(t, g, false)
	close(release)
	must(t, <-sent)
	must(t, <-takeover)
	retired(t, g, true)
	mu.Lock()
	defer mu.Unlock()
	reject(t, f.call(g, r), "NOT_YOURS")
	page := must(t, f.call(f.p, inbox("A", "room", 0))).(wire.InboxData)
	if page.After != 1 || len(page.Messages) != 1 || page.Messages[0].Text != r.Text {
		t.Fatal(page)
	}
}

func TestConcurrentRetriesAndQuota(t *testing.T) {
	for _, duplicate := range []bool{false, true} {
		f := setup(t)
		f.enable(t, config(1, "L0"))
		check(t, f.ChannelsLocked([]wire.Channel{room("room", "public", "w", "A", "B")}), "")
		drivers := []*table.Grant{f.driver(t), f.driver(t)}
		start := make(chan struct{})
		const n = 32
		results := make(chan wire.Response, n)
		var mu sync.Mutex
		for i := range n {
			go func() {
				<-start
				id := i + 2
				if duplicate {
					id = 2
				}
				mu.Lock()
				defer mu.Unlock()
				results <- f.call(drivers[i%2], send(id, "room", "w"))
			}()
		}
		close(start)
		writes := 0
		for range n {
			res := <-results
			switch {
			case res.OK && !res.Replayed:
				writes++
			case duplicate:
				if !res.Replayed {
					t.Fatal("lost retry")
				}
				must(t, res)
			default:
				reject(t, res, "ORDER_BLOCKED")
			}
		}
		mu.Lock()
		if writes != 1 || f.store.syncs != 3 {
			t.Fatalf("writes=%d syncs=%d", writes, f.store.syncs)
		}
		mu.Unlock()
	}
}
