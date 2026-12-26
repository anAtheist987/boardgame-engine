package wire

import (
	"crypto/sha256"
	"encoding/hex"
)

// These hooks preserve defaults and concrete result types when a DTO is
// embedded in another JSON record. Decode packets directly at the boundary
// so even errors from the outermost JSON parser are sanitized.
func (r Request) MarshalJSON() ([]byte, error)  { return Canonical(r) }
func (r Response) MarshalJSON() ([]byte, error) { return Canonical(r) }

func (r *Request) UnmarshalJSON(b []byte) error {
	var err error
	*r, err = DecodeRequest(b)
	return err
}

func (r *Response) UnmarshalJSON(b []byte) error {
	var err error
	*r, err = DecodeResponse(b)
	return err
}

// Digest hashes canonical bytes without a line terminator.
func Digest(v any) (string, error) {
	b, err := Canonical(v)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:]), nil
}
