package serve

import (
	"errors"
	"reflect"

	"bge.invalid/engine/game"
	"bge.invalid/engine/provider/proto"
	"bge.invalid/engine/wire"
)

// The frozen exec API has no Tx constructor. Limit the compatibility
// bridge to a fresh SDK-owned value. Resolve by name, check the exact
// function types, and fail closed on layout changes. No engine Tx or
// provider-owned memory is ever modified. Replace with game.NewTx when
// the host API offers one.
func transaction[S any](t *callbacks[S]) *game.Tx[S] {
	tx := new(game.Tx[S])
	v := reflect.ValueOf(tx).Elem()
	if v.NumField() != 5 {
		panic(proto.ErrProtocol)
	}
	set := func(name string, fn any) {
		f := v.FieldByName(name)
		if f.Type() != reflect.TypeOf(fn) {
			panic(proto.ErrProtocol)
		}
		reflect.NewAt(f.Type(), f.Addr().UnsafePointer()).Elem().Set(reflect.ValueOf(fn))
	}
	set("read", t.read)
	set("emit", t.emit)
	set("draw", t.draw)
	set("boundary", t.boundary)
	set("join", t.join)
	return tx
}

// Match only the concrete error returned by game.Reject, including
// wrapped denials. Never use provider error text to build a public reply.
func denial(err error) *proto.Reject {
	dst := reflect.New(reflect.TypeOf(game.Reject("", "", nil)))
	if !errors.As(err, dst.Interface()) {
		return nil
	}
	v := dst.Elem()
	refs := v.FieldByName("refs")
	r := &proto.Reject{Code: v.FieldByName("code").String(), Slot: v.FieldByName("slot").String(), RuleRef: wire.Refs{}}
	for i := 0; i < refs.Len(); i++ {
		r.RuleRef = append(r.RuleRef, refs.Index(i).String())
	}
	return r
}
