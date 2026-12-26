package stream

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"strconv"
)

// Keep the R1 §8 Terminal Manifest unchanged. Extra per-input evidence
// travels separately so existing closed-schema readers can use the Manifest.
type Manifest struct {
	Denominators Coverage   `json:"denominators"`
	Format       string     `json:"format"`
	Game         string     `json:"game"`
	GitCommit    string     `json:"gitCommit"`
	Arch         string     `json:"goarch"`
	OS           string     `json:"goos"`
	Samples      []Terminal `json:"samples"`
	SeedCount    uint64     `json:"seedCount"`
	WireGame     string     `json:"wireGame"`
}

type Coverage struct {
	Battle    uint64 `json:"battleEndpoints"`
	Canary    uint64 `json:"canaryChecks"`
	Endpoints uint64 `json:"endpointsReached"`
	Invalid   uint64 `json:"invalidMutationRejects"`
	Preview   uint64 `json:"previewPrefixChecks"`
	Replay    uint64 `json:"replayDeterminismChecks"`
	Resample  uint64 `json:"resampleByteDiffChecks"`
	Retry     uint64 `json:"staleRetryChecks"`
}

type Terminal struct {
	Counter uint64            `json:"rngCounter"`
	Seed    string            `json:"seedHex"`
	Index   uint64            `json:"seedIndex"`
	Seq     uint64            `json:"seq"`
	State   string            `json:"stateHash"`
	Steps   uint64            `json:"steps"`
	Receipt string            `json:"terminalReceiptDigest"`
	Views   map[string]string `json:"viewHashes"`
}

// Check the closed shape before typed decoding. encoding/json alone accepts
// duplicate keys, case aliases, nulls and absent required zero-valued fields.
// All strings in this schema are subsequently checked against ASCII domains.
func Decode(data []byte, dst any) bool {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if !shape(d, reflect.TypeOf(dst).Elem()) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF && json.Unmarshal(data, dst) == nil
}

func shape(d *json.Decoder, typ reflect.Type) bool {
	tok, err := d.Token()
	if err != nil {
		return false
	}
	switch typ.Kind() {
	case reflect.Bool:
		_, ok := tok.(bool)
		return ok
	case reflect.Uint64:
		n, ok := tok.(json.Number)
		if !ok {
			return false
		}
		_, err := strconv.ParseUint(string(n), 10, 53)
		return err == nil
	case reflect.String:
		_, ok := tok.(string)
		return ok
	case reflect.Slice:
		if tok != json.Delim('[') {
			return false
		}
		for d.More() {
			if !shape(d, typ.Elem()) {
				return false
			}
		}
		end, err := d.Token()
		return err == nil && end == json.Delim(']')
	case reflect.Map, reflect.Struct:
		if tok != json.Delim('{') {
			return false
		}
		seen := make(map[string]bool)
		for d.More() {
			key, err := d.Token()
			k, ok := key.(string)
			if err != nil || !ok || seen[k] {
				return false
			}
			seen[k] = true
			var field reflect.Type
			if typ.Kind() == reflect.Map {
				field = typ.Elem()
			} else {
				for i := 0; i < typ.NumField(); i++ {
					f := typ.Field(i)
					if f.Tag.Get("json") == k {
						field = f.Type
						break
					}
				}
			}
			if field == nil || !shape(d, field) {
				return false
			}
		}
		end, err := d.Token()
		return err == nil && end == json.Delim('}') &&
			(typ.Kind() == reflect.Map || len(seen) == typ.NumField())
	}
	return false
}

const manifestVersion = "bge-r1-replay-manifest-v1"

var (
	id     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,95}$`)
	commit = regexp.MustCompile(`^[a-f0-9]{40}$`)
	hex64  = regexp.MustCompile(`^[a-f0-9]{64}$`)
	digest = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
)

func sha(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func sameDigest(a, b string) bool { return a == b && digest.MatchString(a) }
func sameSeats(seats []string, a, b map[string]string) bool {
	if len(a) != len(seats) || len(b) != len(seats) {
		return false
	}
	for _, s := range seats {
		if !sameDigest(a[s], b[s]) {
			return false
		}
	}
	return true
}
func encode(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic("invalid synthetic fixture")
	}
	return data
}

func hash(v any) string { return "sha256:" + sha(encode(v)) }
