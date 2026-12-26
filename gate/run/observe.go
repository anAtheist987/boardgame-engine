package run

import "time"

// Observation identifies a contained worker, including its process creation
// identity. Token names its permanent native records.
type Observation struct {
	Reserved, End    time.Time
	Log, Diagnostics string
	State            State
	Token, Birth     string
	Seal             Seal
}

// Observe checks process and evidence under the native reservation. If freeze
// is supplied, call it only for an intact, closed generation one. The callback
// must not try to acquire the same lock or include the Windows lock in a copy.
func Observe(dir string, freeze func(Observation) error) (Observation, error) {
	release, err := lock(dir)
	if err != nil {
		return Observation{}, err
	}
	defer release()
	s, err := open(dir)
	if err != nil || s.gen.Number != 1 {
		return Observation{}, invalid
	}
	st, err := s.inspect()
	if err != nil || st.Status != Running && st.Status != Done && st.Status != Stopped {
		return Observation{}, invalid
	}
	o := Observation{State: st, Token: s.j.Token, Birth: s.j.Worker.Birth, Seal: s.j.Seal, Reserved: s.j.Reserved}
	if st.Closed {
		var t terminal
		if load(s.attempt("done"), &t) != nil || t.Journal != s.j {
			return Observation{}, invalid
		}
		o.End, o.Log, o.Diagnostics = t.End, t.Log, t.Diagnostics
	}
	if freeze != nil {
		if !st.Closed || st.Status != Stopped && st.Status != Done {
			return Observation{}, busy
		}
		if err := freeze(o); err != nil {
			return Observation{}, err
		}
	}
	return o, nil
}

// Records reconstructs the framed record digests for a pinned observation.
// The caller must still check archive completeness and replay every unit.
func (o Observation) Records(last bool) map[string]string {
	id := identity{o.State.PID, o.Birth}
	pulse := beat{o.Token, o.State.Counter, o.State.Wall}
	j := journal{o.Reserved, o.State.Status, o.Token, id, o.Seal}
	t := terminal{j, pulse, o.Log, o.Diagnostics, o.End}
	files := map[string]string{}
	base := "g000001/" + o.Token + "."
	files[base+"pid"] = frameHash(id)
	files[base+"heartbeat"] = frameHash(pulse)
	files[base+"done"] = frameHash(t)
	files[base+"log"] = o.Log
	files[base+"stderr"] = o.Diagnostics
	if o.State.Status == Stopped {
		files[base+"stop"] = frameHash(o.Token)
		files[base+"ack"] = frameHash(o.Token)
	}
	if last {
		files["g000001/state"] = frameHash(j)
	}
	return files
}
func frameHash(v any) string {
	b := encode(v)
	return sum(append([]byte(sum(b)+"\n"), b...))
}

// PinnedRecords computes the expected generation-one metadata from external
// pins. Files must be in native pin order with actual SHA-256 values.
func PinnedRecords(p Plan, worker, platform, arch string, files []Input) (string, map[string]string) {
	m := manifest{p, worker, files, platform, arch}
	digest := sum(encode(m))
	g := frameHash(generation{1, "initial", digest})
	return digest, map[string]string{"current": g, "plan": frameHash(m), "g000001/generation": g}
}
