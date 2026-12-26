package paired

import (
	"strings"
	"time"

	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/run"
)

// Derive a fresh queue name for every approved range, including a restart
// from zero. A lost response cannot be turned into a new launch.
func binding(m Manifest, l launch) string { return hash([]any{hash(m), l}) }
func jobName(m Manifest, l launch) string { return "pair-" + binding(m, l)[:24] }

type peerPulse struct {
	Binding, CPUs    string
	First, Now       run.Observation
	StopAcknowledged bool
}

func (r remoteSite) launchPeer(m Manifest, l launch) (run.Observation, error) {
	var o run.Observation
	if !r.queued() {
		err := r.native(m, "launch", l, &o)
		return o, err
	}
	if err := r.begin(jobName(m, l), m.Linux.Revision, r.command(m, "admit", l)); err != nil {
		return o, err
	}
	p, err := r.peer(m, l, o, false)
	return p.First, err
}

// Poll only after the exact start acknowledgement. An empty live pulse is
// allowed during checkout and initial pinning, never after worker readiness.
func (r remoteSite) peer(m Manifest, l launch, first run.Observation, stop bool) (peerPulse, error) {
	var zero peerPulse
	id := binding(m, l)
	args := []string{"pulse", "pair-" + id[:24], m.Linux.Revision}
	starting := first == (run.Observation{})
	deadline := time.Now().Add(r.waitBudget())
	if stop {
		if starting {
			return zero, refused
		}
		args = append(args, "--stop", hash(first))
		deadline = time.Now().Add(time.Minute)
	}
	for time.Now().Before(deadline) {
		s, err := r.Call(args...)
		if err != nil {
			return zero, refused
		}
		args = args[:3] // never repeat even the stop request
		head, body, ok := strings.Cut(s, "\n")
		state, cpus, _ := strings.Cut(head, " ")
		if starting && (s == "queued\n" || state == "running" && body == "\n") {
			time.Sleep(time.Second)
			continue
		}
		var p peerPulse
		if !ok || (state != "running" && state != "finished") || !strings.HasSuffix(body, "\n") ||
			!bridge.Canonical([]byte(strings.TrimSuffix(body, "\n")), &p) || p.Binding != id || cpus != p.CPUs ||
			cpus == "" || strings.Count(cpus, ",")+1 != m.Plan.LinuxWidth || !starting && p.First != first ||
			!continuity(p.First, p.Now, l.From, l.Limit) {
			return zero, refused
		}
		if p.StopAcknowledged && (!p.Now.State.Closed || p.Now.State.Status != run.Stopped) {
			return zero, refused
		}
		if state == "finished" {
			if !p.Now.State.Closed || stop && !p.StopAcknowledged {
				return zero, refused
			}
			return p, nil
		}
		if !p.Now.State.Closed && !stop {
			return p, nil
		}
		// Never report closure before the queue commits its exit status.
		time.Sleep(250 * time.Millisecond)
	}
	return zero, refused
}

func (c *controller) admitted() bool {
	return c.remote.queued() && c.dispatch.Proposal.Attempt != "" && c.dispatch.Window.Linux < c.dispatch.Window.Limit
}
func (c *controller) peerState(stop bool) (run.Observation, error) {
	d := c.dispatch
	l := launch{d.Proposal.Attempt, d.Window.Linux, d.Window.Limit, c.l.last()}
	if c.ack.Linux == (run.Observation{}) {
		return run.Observation{}, refused
	}
	p, err := c.remote.peer(c.m, l, c.ack.Linux, stop)
	return p.Now, err
}
