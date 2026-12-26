package remote

import (
	"os/exec"
	"runtime"
	"sync"
	"time"

	"bge.invalid/engine/provider/proto"
)

// The cleanup argument must not retain the factory or the session.
type session struct{ *owner }
type owner struct {
	mu     sync.Mutex
	spec   Spec
	child  *process
	closed bool
}
type process struct {
	wait   func() error
	kill   func()
	conn   *proto.Conn
	info   proto.Info
	id, cb int64
}

func newSession(spec Spec) *session {
	s := &session{&owner{spec: spec}}
	runtime.AddCleanup(s, func(o *owner) { o.reap() }, s.owner)
	return s
}
func (o *owner) reap() error {
	if p := o.child; p != nil {
		// Join an in-flight timeout before the sole Wait can release the
		// child identity. No later callback can signal a reused group.
		p.kill()
		o.child = nil
		// A refused or failed stop can leave an uncooperative child alive.
		// Keep a sole waiter for eventual exit, but never block the caller
		// indefinitely or launch a replacement alongside that child.
		done := make(chan struct{})
		go func() { _ = p.wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(time.Second):
			o.closed = true
			return proto.ErrProtocol
		}
	}
	return nil
}

func (s *session) run(fn func(*process)) {
	defer runtime.KeepAlive(s)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.locked(fn)
}

func launch(spec Spec, begin func(*exec.Cmd) (func(), error)) *process {
	cmd := exec.Command(spec.Command, spec.Args...)
	cmd.Env = []string{} // no inherited credentials or match data
	in, err := cmd.StdinPipe()
	must(err)
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		panic(proto.ErrProtocol)
	}
	// nil Stderr maps directly to the null device, with no copier.
	kill, err := begin(cmd)
	must(err)
	return &process{wait: cmd.Wait, kill: sync.OnceFunc(func() {
		kill()
		// Unblock protocol I/O even if a descendant retained a pipe
		// and the owner check refused to signal the group.
		_ = in.Close()
		_ = out.Close()
	}), conn: proto.New(out, in)}
}

func (s *session) locked(fn func(*process)) {
	if s.closed || s.spec.Timeout <= 0 {
		panic(proto.ErrProtocol)
	}
	fresh := s.child == nil
	if fresh {
		s.child = launch(s.spec, start)
	}
	p := s.child
	expired := make(chan struct{})
	timer := time.AfterFunc(s.spec.Timeout, func() { p.kill(); close(expired) })
	defer func() {
		failed := recover() != nil
		if !timer.Stop() {
			<-expired
			failed = true
		}
		if failed {
			s.reap()
			panic(proto.ErrProtocol)
		}
	}()
	if fresh {
		must(p.exchange("hello", proto.Empty{}, &p.info, nil))
		if !p.info.Valid() || p.info.Versions != s.spec.Versions || p.info.Privacy != s.spec.Privacy {
			panic(proto.ErrProtocol)
		}
	}
	fn(p)
}

func (s *session) close() (err error) {
	defer runtime.KeepAlive(s)
	s.mu.Lock()
	defer s.mu.Unlock()
	defer func() {
		s.closed = true
		if recover() != nil {
			err = proto.ErrProtocol
		}
		if s.reap() != nil {
			err = proto.ErrProtocol
		}
	}()
	if s.child != nil {
		s.locked(func(p *process) { must(p.exchange("bye", proto.Empty{}, &proto.Empty{}, nil)) })
	}
	return nil
}
