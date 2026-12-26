package proto

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"

	"bge.invalid/engine/wire"
)

const MaxBytes = 8 << 20

var ErrProtocol = errors.New("invalid provider exchange")

type Conn struct {
	in  *bufio.Scanner
	out io.Writer
}

func New(in io.Reader, out io.Writer) *Conn {
	s := bufio.NewScanner(in)
	s.Buffer(make([]byte, 4096), MaxBytes+1)
	s.Split(func(b []byte, eof bool) (int, []byte, error) {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			if bytes.IndexByte(b[:i], '\r') >= 0 {
				return 0, nil, ErrProtocol
			}
			return i + 1, b[:i], nil
		}
		if eof && len(b) != 0 {
			return 0, nil, ErrProtocol
		}
		return 0, nil, nil
	})
	return &Conn{s, out}
}

func (c *Conn) Read() (Message, error) {
	if !c.in.Scan() {
		return Message{}, ErrProtocol
	}
	var m Message
	if Decode(c.in.Bytes(), &m) != nil || !m.valid() {
		return Message{}, ErrProtocol
	}
	return m, nil
}

func (c *Conn) Write(m Message) error {
	if !m.valid() {
		return ErrProtocol
	}
	b, err := wire.Canonical(m)
	if err != nil || len(b) > MaxBytes {
		return ErrProtocol
	}
	n, err := c.out.Write(append(b, '\n'))
	if err != nil || n != len(b)+1 {
		return ErrProtocol
	}
	return nil
}

// Decode into a fresh DTO. Canonical round-trip equality enforces exact
// spelling, required keys and nullability despite encoding/json's defaults.
// Decode the original so a noncanonical raw state cannot be repaired.
func Decode(raw []byte, dst any) error {
	canon, err := wire.CanonicalJSON(raw)
	if err != nil {
		return ErrProtocol
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil {
		return ErrProtocol
	}
	switch x := dst.(type) {
	case *Setup:
		numbers(x.Config.Variants)
	case *Allow:
		numbers(x.Fields)
		if !wire.ValidFields(x.Fields) {
			return ErrProtocol
		}
	case *wire.View:
		for _, e := range x.Entities {
			numbers(e.Facets)
		}
		for _, p := range x.Panels {
			numbers(p.Props)
		}
	case *Event:
		if x.Event != nil {
			numbers(x.Event.Fields)
		}
	}
	back, err := wire.Canonical(dst)
	if err != nil || !bytes.Equal(canon, back) {
		return ErrProtocol
	}
	return nil
}

// wire.Fields represents JSON integers as int64, never float64.
func numbers(f wire.Fields) {
	for _, k := range slices.Sorted(maps.Keys(f)) {
		if n, ok := f[k].(json.Number); ok {
			f[k], _ = n.Int64()
		}
	}
}

func ValidState(b []byte) bool {
	canon, err := wire.CanonicalJSON(b)
	return err == nil && bytes.Equal(b, canon)
}
