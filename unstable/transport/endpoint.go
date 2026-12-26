// Package transport carries one serialized wire exchange at a time on a local,
// already bound stream. No protocol operation can select or change a grant.
package transport

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"unicode/utf8"

	"bge.invalid/engine/kernel/wire"
)

var (
	ErrBinding = errors.New("missing or conflicting local binding")
	ErrStream  = errors.New("local stream unavailable")
)

// ResolveEndpoint never searches ancestors or treats an invalid source as absent.
func ResolveEndpoint() (string, error) {
	ep, set := os.LookupEnv("BGE_ENDPOINT")
	if set && !validAddress(ep) {
		return "", ErrBinding
	}
	const name = ".bge-seat"
	info, err := os.Lstat(name)
	if errors.Is(err, os.ErrNotExist) && set {
		return ep, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return "", ErrBinding
	}
	f, err := os.Open(name)
	if err != nil {
		return "", ErrBinding
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", ErrBinding
	}
	const limit = 4096
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return "", ErrBinding
	}
	line := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	if !validAddress(line) || (set && ep != line) {
		return "", ErrBinding
	}
	return line, nil
}

func validAddress(s string) bool {
	return s != "" && utf8.ValidString(s) && !strings.ContainsAny(s, "\x00\r\n") && localAddress(s)
}

// Listen reserves one local endpoint. Use Addr().String() for the chosen name.
func Listen(endpoint string) (net.Listener, error) {
	if endpoint != "" && !validAddress(endpoint) {
		return nil, ErrBinding
	}
	return listenLocal(endpoint)
}

func Dial(ctx context.Context, endpoint string) (*Client, error) {
	if !validAddress(endpoint) {
		return nil, ErrBinding
	}
	conn, err := dialLocal(ctx, endpoint)
	if err != nil {
		return nil, ErrStream
	}
	return NewClient(conn), nil
}

// RoundTrip is the stateless CLI entry point. Never retry a transmitted write.
func RoundTrip(ctx context.Context, req wire.Request) wire.Response {
	ep, err := ResolveEndpoint()
	if err != nil {
		return wire.Failure("NOT_YOURS")
	}
	c, err := Dial(ctx, ep)
	if err != nil {
		return wire.Failure("INTERNAL")
	}
	defer c.Close()
	return c.Call(ctx, req)
}
