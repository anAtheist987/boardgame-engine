package im

import (
	"errors"
	"fmt"
	"reflect"
)

// Private method identities distinguish generic origins without parsing type
// strings. Only named types from this package qualify: embedding a Vec in a
// foreign struct promotes its methods but cannot grant it container status.
type vector interface{ imVector() }
type mapping interface{ imMapping() }
type set interface{ imSet() }
type optional interface{ imOptional() }

func (Vec[T]) imVector()     {}
func (Map[K, V]) imMapping() {}
func (Set[K]) imSet()        {}
func (Opt[T]) imOptional()   {}

// ProofOf checks all of T, including private fields.
func ProofOf[T any]() error { return Proof(reflect.TypeFor[T]()) }

// Proof returns the first path that may contain mutable aliases or a
// non-game scalar. It inspects types only and never invokes user code.
func Proof(t reflect.Type) error {
	if t == nil {
		return errors.New("$: missing type")
	}
	return check(t, "$", make(map[reflect.Type]bool))
}

func check(t reflect.Type, path string, active map[reflect.Type]bool) error {
	switch t.Kind() {
	case reflect.Bool, reflect.String, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return nil
	case reflect.Array:
		return check(t.Elem(), path+"[]", active)
	case reflect.Struct:
		// A back edge through a persistent collection adds no new fields. Its
		// enclosing visit still has to prove all siblings before it can succeed.
		if active[t] {
			return nil
		}
		active[t] = true
		defer delete(active, t)
		if localContainerCandidate(t) {
			switch {
			case t.Implements(reflect.TypeFor[vector]()), t.Implements(reflect.TypeFor[set]()):
				return check(t.Field(0).Type.Elem(), path+"[]", active)
			case t.Implements(reflect.TypeFor[mapping]()):
				pair := t.Field(0).Type.Elem()
				if err := check(pair.Field(0).Type, path+".Key", active); err != nil {
					return err
				}
				return check(pair.Field(1).Type, path+".Value", active)
			case t.Implements(reflect.TypeFor[optional]()):
				return check(t.Field(0).Type, path+".Value", active)
			}
		}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if err := check(f.Type, path+"."+f.Name, active); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("%s: unsupported %s", path, t.Kind())
	}
}

// Exclude promoted markers even on future wrappers in this package.
func localContainerCandidate(t reflect.Type) bool {
	if t.PkgPath() != reflect.TypeFor[vector]().PkgPath() {
		return false
	}
	for i := 0; i < t.NumField(); i++ {
		if t.Field(i).Anonymous {
			return false
		}
	}
	return true
}
