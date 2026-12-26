// Package replay serves one validated, synthetic seat recording from memory.
package replay

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"bge.invalid/engine/kernel/wire"
)

const help = "bge serve --replay FILE [--listen 127.0.0.1:0]\nServe one synthetic recording on loopback until interrupted. GET /, /fixture or /frames/0.\n"

// Run takes the arguments following serve. Only advertise a ready listener.
func Run(ctx context.Context, args []string, out io.Writer) int {
	// Help is local even after a filename. Do not open the supplied file
	// or bind a listener just to explain the command.
	if slices.Contains(args, "--help") {
		if n, err := io.WriteString(out, help); err != nil || n != len(help) {
			return wire.ExitInternal
		}
		return wire.ExitOK
	}
	path, addr, ok := arguments(args)
	if !ok {
		return wire.ExitUsage
	}
	if ctx.Err() != nil {
		return wire.ExitOK
	}
	rec, ok := load(path)
	if !ok {
		return wire.ExitUsage
	}
	ln, err := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(addr))
	if err != nil {
		return wire.ExitInternal
	}
	defer ln.Close()
	host := ln.Addr().String()
	server := &http.Server{
		Handler: rec.handler(host), ErrorLog: log.New(io.Discard, "", 0),
		ReadTimeout: 5 * time.Second, WriteTimeout: 15 * time.Second,
		IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
		DisableGeneralOptionsHandler: true,
	}
	// Serve can return as soon as the listener closes. Also close active
	// connections before returning to the caller, including on a serve error.
	defer server.Close()
	stop := context.AfterFunc(ctx, func() { server.Close() })
	defer stop()
	if ctx.Err() != nil {
		return wire.ExitOK
	}
	line := "http://" + host + "\n"
	if n, err := io.WriteString(out, line); err != nil || n != len(line) {
		return wire.ExitInternal
	}
	if err := server.Serve(ln); err != http.ErrServerClosed || ctx.Err() == nil {
		return wire.ExitInternal
	}
	return wire.ExitOK
}

func arguments(args []string) (string, netip.AddrPort, bool) {
	var path, listen string
	for len(args) > 0 {
		if len(args) < 2 || args[1] == "" || strings.HasPrefix(args[1], "-") {
			return "", netip.AddrPort{}, false
		}
		switch {
		case args[0] == "--replay" && path == "":
			path = args[1]
		case args[0] == "--listen" && listen == "":
			listen = args[1]
		default:
			return "", netip.AddrPort{}, false
		}
		args = args[2:]
	}
	if listen == "" {
		listen = "127.0.0.1:0"
	}
	addr, err := netip.ParseAddrPort(listen)
	return path, addr, path != "" && err == nil && addr.Addr().IsLoopback() && addr.Addr().Zone() == ""
}

const maxBytes = 8 << 20

func load(path string) (*recording, bool) {
	// Reject network/device paths before any filesystem lookup.
	if strings.HasPrefix(strings.ReplaceAll(path, "\\", "/"), "//") {
		return nil, false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || len(b) > maxBytes {
		return nil, false
	}
	return decode(b)
}

type recording struct {
	meta, fixture []byte
	frames        [][]byte
}

func (rec *recording) handler(host string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "application/json; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		origins := r.Header.Values("Origin")
		if r.Host != host || len(origins) > 1 || (len(origins) == 1 && origins[0] != "http://"+host) ||
			r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet {
			h.Set("Allow", "GET")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		// Match the original target, without redirects, unescaping or path cleaning.
		var body []byte
		switch r.RequestURI {
		case "/":
			body = rec.meta
		case "/fixture":
			body = rec.fixture
		default:
			s, ok := strings.CutPrefix(r.RequestURI, "/frames/")
			i, err := strconv.Atoi(s)
			if !ok || err != nil || i < 0 || i >= len(rec.frames) || strconv.Itoa(i) != s {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			body = rec.frames[i]
		}
		w.Write(body)
	})
}
