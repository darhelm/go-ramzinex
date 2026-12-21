// Package utils holds helpers used by the Ramzinex client.
package utils

import (
	"encoding"
	"fmt"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
)

// field is one query parameter of a struct type. index is the path used by
// reflect.Value.FieldByIndexErr, so fields of embedded structs are included.
type field struct {
	name  string
	index []int
}

// fieldCache maps a reflect.Type to its []field.
var fieldCache sync.Map

var textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()

// StructToURLParams encodes a struct, a map with string keys, or a pointer to
// either as a URL query string. A nil input gives an empty string.
//
// Struct fields use the name in their json tag; fields without a tag or tagged
// "-" are skipped, and embedded structs are flattened. Zero values and nil
// pointers are left out, so use a pointer to send a zero value such as false.
// Slices and arrays repeat the key once per element.
func StructToURLParams(input any) (string, error) {
	v := reflect.ValueOf(input)
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return "", nil
		}
		v = v.Elem()
	}

	values := url.Values{}
	switch v.Kind() {
	case reflect.Invalid:
		return "", nil
	case reflect.Struct:
		for _, f := range fieldsOf(v.Type()) {
			fv, err := v.FieldByIndexErr(f.index)
			if err != nil || fv.IsZero() {
				continue // Zero value, or a field of a nil embedded pointer.
			}
			if err := add(values, f.name, fv); err != nil {
				return "", err
			}
		}
	case reflect.Map:
		if v.Type().Key().Kind() != reflect.String {
			return "", fmt.Errorf("map keys must be strings, got %s", v.Type().Key())
		}
		for it := v.MapRange(); it.Next(); {
			if err := add(values, it.Key().String(), it.Value()); err != nil {
				return "", err
			}
		}
	default:
		return "", fmt.Errorf("input must be a struct or a map, got %s", v.Type())
	}
	return values.Encode(), nil
}

// add appends the value v under key, repeating the key for slices.
func add(values url.Values, key string, v reflect.Value) error {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return nil
		}
		if v.Type().Implements(textMarshalerType) {
			break
		}
		v = v.Elem()
	}

	if v.IsValid() && v.CanInterface() && v.Type().Implements(textMarshalerType) {
		text, err := v.Interface().(encoding.TextMarshaler).MarshalText()
		if err != nil {
			return fmt.Errorf("parameter %q: %w", key, err)
		}
		values.Add(key, string(text))
		return nil
	}

	switch v.Kind() {
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			if err := add(values, key, v.Index(i)); err != nil {
				return err
			}
		}
	case reflect.String:
		values.Add(key, v.String())
	case reflect.Bool:
		values.Add(key, strconv.FormatBool(v.Bool()))
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		values.Add(key, strconv.FormatInt(v.Int(), 10))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		values.Add(key, strconv.FormatUint(v.Uint(), 10))
	case reflect.Float32, reflect.Float64:
		values.Add(key, strconv.FormatFloat(v.Float(), 'f', -1, v.Type().Bits()))
	default:
		return fmt.Errorf("parameter %q: unsupported type %s", key, v.Type())
	}
	return nil
}

// fieldsOf returns the query parameters of the struct type t, cached per type.
func fieldsOf(t reflect.Type) []field {
	if cached, ok := fieldCache.Load(t); ok {
		return cached.([]field)
	}
	cached, _ := fieldCache.LoadOrStore(t, collect(t, nil, map[string]bool{}, map[reflect.Type]bool{}))
	return cached.([]field)
}

// collect lists the direct fields of t before those of its embedded structs,
// so an outer field hides an embedded one with the same name.
func collect(t reflect.Type, prefix []int, names map[string]bool, visited map[reflect.Type]bool) []field {
	if visited[t] {
		return nil
	}
	visited[t] = true

	var fields []field
	var embedded []reflect.StructField
	for i := range t.NumField() {
		sf := t.Field(i)
		tag, tagged := sf.Tag.Lookup("json")
		name, _, _ := strings.Cut(tag, ",")

		if sf.Anonymous && name == "" && structType(sf.Type) != nil {
			embedded = append(embedded, sf)
			continue
		}
		if !sf.IsExported() || !tagged || tag == "-" {
			continue
		}
		if name == "" {
			name = sf.Name
		}
		if !names[name] {
			names[name] = true
			fields = append(fields, field{name: name, index: join(prefix, i)})
		}
	}
	for _, sf := range embedded {
		fields = append(fields, collect(structType(sf.Type), join(prefix, sf.Index[0]), names, visited)...)
	}
	return fields
}

// structType returns t, or the type t points to, if it is a struct, else nil.
func structType(t reflect.Type) reflect.Type {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil
	}
	return t
}

func join(prefix []int, i int) []int {
	return append(append(make([]int, 0, len(prefix)+1), prefix...), i)
}
