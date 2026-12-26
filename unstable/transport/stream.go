package transport

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"bge.invalid/engine/kernel/wire"
)

type Handler func(context.Context, wire.Request) wire.Response

// Close can wake Accept or Read before it releases the endpoint. If the
// cancellation callback already started, wait for it instead of closing twice.
func closeOnCancel(ctx context.Context, c io.Closer) func() {
	closed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		c.Close()
		close(closed)
	})
	return func() {
		if stop() {
			c.Close()
		} else {
			<-closed
		}
	}
}

// Serve shuts down active streams before returning control to the store owner.
func Serve(ctx context.Context, ln net.Listener, h Handler) error {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	closeListener := closeOnCancel(ctx, ln)
	defer func() {
		cancel()
		closeListener()
		wg.Wait()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return ErrStream
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = ServeConn(ctx, conn, h)
		}()
	}
}

// ServeConn finishes writing one reply before dispatching another request.
// Never pass IO errors or recovered panic payloads to the peer.
func ServeConn(ctx context.Context, conn net.Conn, h Handler) error {
	finish := closeOnCancel(ctx, conn)
	defer finish()
	reader := bufio.NewReader(conn)
	for ctx.Err() == nil {
		raw, err := readLine(reader, wire.MaxRequestBytes)
		if err != nil {
			if err == io.EOF || ctx.Err() != nil {
				return nil
			}
			if err == errOversize {
				_ = send(conn, wire.Failure("USAGE"))
			}
			return ErrStream
		}
		req, err := wire.DecodeRequest(raw)
		if err != nil {
			if err := send(conn, wire.Failure(wire.ErrorCode(err))); err != nil {
				return err
			}
			continue
		}
		resp := invoke(ctx, h, req)
		if err := send(conn, resp); err != nil {
			return err
		}
	}
	return nil
}

func invoke(ctx context.Context, h Handler, req wire.Request) (resp wire.Response) {
	defer func() {
		if recover() != nil {
			resp = lostReply(req)
		}
	}()
	if h == nil {
		return wire.Failure("NOT_YOURS")
	}
	resp = h(ctx, req)
	if !Matches(req, resp) {
		return lostReply(req)
	}
	return resp
}

func send(conn net.Conn, resp wire.Response) error {
	packet, err := wire.Canonical(resp)
	if err != nil || writeLine(conn, packet) != nil {
		return ErrStream
	}
	return nil
}

type Client struct {
	conn   net.Conn
	reader *bufio.Reader
	busy   chan struct{}
}

func NewClient(conn net.Conn) *Client {
	return &Client{conn: conn, reader: bufio.NewReader(conn), busy: make(chan struct{}, 1)}
}

func (c *Client) Close() error {
	if err := c.conn.Close(); err != nil {
		return ErrStream
	}
	return nil
}

// Call retires a broken stream even when the next caller would be a read.
// Otherwise a delayed reply could be mistaken for the next response.
func (c *Client) Call(ctx context.Context, req wire.Request) wire.Response {
	select {
	case c.busy <- struct{}{}:
		defer func() { <-c.busy }()
	case <-ctx.Done():
		return wire.Failure("INTERNAL")
	}
	packet, err := wire.Canonical(req)
	if err != nil || len(packet) > wire.MaxRequestBytes {
		return wire.Failure("USAGE")
	}
	if ctx.Err() != nil {
		return wire.Failure("INTERNAL")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	if writeLine(c.conn, packet) == nil {
		// A projected log page can be larger than a request.
		raw, err := readLine(c.reader, 64<<20)
		if err == nil && c.reader.Buffered() == 0 {
			resp, err := wire.DecodeResponse(raw)
			if err == nil && Matches(req, resp) {
				return resp
			}
		}
	}
	c.Close()
	return lostReply(req)
}

func lostReply(req wire.Request) wire.Response {
	if req.IsWrite() {
		return wire.Failure("OUTCOME_UNKNOWN")
	}
	return wire.Failure("INTERNAL")
}

var errOversize = errors.New("oversized frame")

func readLine(reader *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		part, err := reader.ReadSlice('\n')
		if len(line)+len(part) > limit+2 {
			return nil, errOversize
		}
		line = append(line, part...)
		switch err {
		case bufio.ErrBufferFull:
			continue
		case nil:
			line = bytes.TrimSuffix(line[:len(line)-1], []byte{'\r'})
			if len(line) > limit {
				return nil, errOversize
			}
			return line, nil
		case io.EOF:
			if len(line) == 0 {
				return nil, io.EOF
			}
		}
		return nil, ErrStream
	}
}

func writeLine(conn net.Conn, packet []byte) error {
	buf := append(packet, '\n')
	if n, err := conn.Write(buf); err != nil || n != len(buf) {
		return ErrStream
	}
	return nil
}
