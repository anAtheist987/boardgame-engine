package wire

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

func idChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

// IDs, command IDs and reference parts share an ASCII alphabet.
func token(s, punctuation string) bool {
	for i := 0; i < len(s); i++ {
		if !idChar(s[i]) && strings.IndexByte(punctuation, s[i]) < 0 {
			return false
		}
	}
	return s != ""
}

func ValidID(s string) bool {
	return len(s) <= 96 && token(s, ".:-") && idChar(s[0])
}

func ValidCommandID(s string) bool {
	return len(s) >= 16 && len(s) <= 64 && token(s, "-")
}

func ValidBasis(s string) bool {
	id, ver, ok := strings.Cut(s, "@")
	if !ok || !ValidID(id) || len(ver) > 16 {
		return false
	}
	n, err := integer(ver)
	return err == nil && n > 0
}

func scalar(v any) bool {
	switch x := v.(type) {
	case string:
		return utf8.ValidString(x)
	case bool:
		return true
	}
	return scalarInt(v)
}

func scalarInt(v any) bool {
	switch v.(type) {
	case int, int8, int16, int32, int64:
		n := reflect.ValueOf(v).Int()
		return n >= -MaxInt && n <= MaxInt
	}
	return false
}

func ValidFields(f Fields) bool { return propertiesOK(f, scalar) }

func propertiesOK[T any](f map[string]T, check func(T) bool) bool {
	for _, k := range slices.Sorted(maps.Keys(f)) {
		if !ValidID(k) || !check(f[k]) {
			return false
		}
	}
	return true
}

func every[T any](a []T, check func(T) bool) bool {
	for _, v := range a {
		if !check(v) {
			return false
		}
	}
	return true
}

func distinct[T comparable](a []T) bool {
	seen := make(map[T]bool, len(a))
	for _, s := range a {
		if seen[s] {
			return false
		}
		seen[s] = true
	}
	return true
}

func ids(a []string) bool { return every(a, ValidID) && distinct(a) }

func one(s Step, name string) bool {
	return s.Name == name && len(s.IDs) == 1
}

func pathOK(p Path) bool {
	for _, s := range p {
		if !ValidID(s.Name) || (s.IDs == nil) == (s.Number == nil) || !ids(s.IDs) {
			return false
		}
	}
	return len(p) == 0 || one(p[0], "kind")
}

func actionOK(cmd string, a Action) bool {
	p := a.Path
	if len(p) == 0 || !pathOK(p) || p[0].IDs[0] != a.Kind {
		return false
	}
	if cmd != "preview" && (cmd == "draft") != strings.HasPrefix(a.Kind, "draft.") {
		return false
	}
	switch a.Kind {
	case "draft.add":
		return len(p) >= 2 && one(p[1], "itemId")
	case "draft.remove":
		return len(p) == 2 && one(p[1], "itemId")
	case "draft.seal":
		return len(p) == 1
	case "undo":
		return cmd == "preview" && len(p) == 2 && p[1].Name == "to" && p[1].Number != nil && *p[1].Number >= 0
	case "amend":
		return len(p) >= 3 && one(p[1], "reason") && one(p[2], "patch")
	default:
		return !strings.HasPrefix(a.Kind, "draft.")
	}
}

func level(s string) bool { return s == "L0" || s == "L1" || s == "L2" }

func policyOK(p Policy) bool {
	return level(p.Level) && propertiesOK(p.Overrides, level) && every(p.Orders, orderOK)
}

func orderOK(o Order) bool {
	if !ValidID(o.Kind) || !ValidID(o.Field) || !ValidID(o.Source) {
		return false
	}
	switch o.Op {
	case "eq":
		return scalar(o.Value)
	case "le", "ge":
		return scalarInt(o.Value)
	case "excludes":
		s, ok := o.Value.(string)
		return ok && ValidID(s)
	}
	return false
}
