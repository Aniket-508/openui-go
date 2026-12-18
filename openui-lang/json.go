package openuilang

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"slices"
	"strconv"
)

// maxJSONDepth bounds nesting in JSON read from the host (tool results,
// library specs, saved state).
const maxJSONDepth = 256

// ParseJSON reads JSON text as a [Value], keeping object keys in the order
// written. A LibrarySpec's prop order is its positional order, and tool
// results keep their key order in events, so prefer this over decoding into
// map[string]any.
func ParseJSON(data []byte) (Value, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := decodeValue(dec, 0)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("openuilang: trailing data after JSON value")
	}
	return v, nil
}

func decodeValue(dec *json.Decoder, depth int) (Value, error) {
	if depth > maxJSONDepth {
		return nil, errors.New("openuilang: JSON nested too deeply")
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case nil:
		return nil, nil
	case bool:
		return Bool(t), nil
	case json.Number:
		f, err := strconv.ParseFloat(string(t), 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return nil, err
		}
		return Number(f), nil
	case string:
		return String(t), nil
	case json.Delim:
		if t == '[' {
			list := List{}
			for dec.More() {
				v, err := decodeValue(dec, depth+1)
				if err != nil {
					return nil, err
				}
				list = append(list, v)
			}
			_, err := dec.Token()
			return list, err
		}
		m := NewMap(0)
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return nil, err
			}
			v, err := decodeValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			m.add(key.(string), v)
		}
		m.order()
		_, err := dec.Token()
		return m, err
	}
	return nil, fmt.Errorf("openuilang: unexpected JSON token %v", tok)
}

// FromGo converts a Go value to a [Value]: nil, bool, numbers, strings,
// slices, arrays, maps with string keys (keys sorted, since Go maps have no
// order), structs through encoding/json, json.RawMessage, and Values
// themselves.
func FromGo(v any) (Value, error) {
	switch v := v.(type) {
	case nil:
		return nil, nil
	case Value:
		return v, nil
	case bool:
		return Bool(v), nil
	case string:
		return String(v), nil
	case float64:
		return Number(v), nil
	case int:
		return Number(v), nil
	case json.Number:
		f, err := v.Float64()
		return Number(f), err
	case json.RawMessage:
		return ParseJSON(v)
	case []any:
		out := make(List, len(v))
		for i, item := range v {
			x, err := FromGo(item)
			if err != nil {
				return nil, err
			}
			out[i] = x
		}
		return out, nil
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		out := NewMap(len(keys))
		for _, k := range keys {
			x, err := FromGo(v[k])
			if err != nil {
				return nil, err
			}
			out.Set(k, x)
		}
		return out, nil
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return Number(rv.Int()), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return Number(rv.Uint()), nil
	case reflect.Float32, reflect.Float64:
		return Number(rv.Float()), nil
	default:
	}
	// Structs, typed maps and slices: through their JSON form.
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return ParseJSON(data)
}

// MarshalJSON writes v as JSON.stringify would: NaN and infinities are
// null, a component is {"type", "props"}, a binding is {"$binding": name}
// and a plan is {"steps": n}. A nil *Map, *Element or *Plan is null.
func MarshalJSON(v Value) []byte {
	return appendJSON(nil, v)
}

// MarshalJSON implements json.Marshaler, keeping key order.
func (m *Map) MarshalJSON() ([]byte, error) { return appendJSON(nil, m), nil }

// UnmarshalJSON implements json.Unmarshaler for a JSON object, keeping key
// order as [ParseJSON] does.
func (m *Map) UnmarshalJSON(data []byte) error {
	v, err := ParseJSON(data)
	if err != nil {
		return err
	}
	obj, ok := v.(*Map)
	if !ok {
		return errors.New("openuilang: JSON value is not an object")
	}
	*m = *obj
	return nil
}

// MarshalJSON implements json.Marshaler.
func (e *Element) MarshalJSON() ([]byte, error) { return appendJSON(nil, e), nil }

// MarshalJSON implements json.Marshaler.
func (p *Plan) MarshalJSON() ([]byte, error) { return appendJSON(nil, p), nil }

// MarshalJSON implements json.Marshaler.
func (b Binding) MarshalJSON() ([]byte, error) { return appendJSON(nil, b), nil }

// MarshalJSON implements json.Marshaler, writing numbers as JavaScript does.
func (n Number) MarshalJSON() ([]byte, error) { return appendJSON(nil, n), nil }

func appendJSON(b []byte, v Value) []byte {
	switch v := v.(type) {
	case nil, exprValue:
		return append(b, "null"...)
	case Bool:
		return strconv.AppendBool(b, bool(v))
	case Number:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return append(b, "null"...)
		}
		return append(b, numberToString(f)...)
	case String:
		return appendJSONString(b, string(v))
	case List:
		b = append(b, '[')
		for i, item := range v {
			if i > 0 {
				b = append(b, ',')
			}
			b = appendJSON(b, item)
		}
		return append(b, ']')
	case *Map:
		if v == nil {
			return append(b, "null"...)
		}
		b = append(b, '{')
		i := 0
		for k, item := range v.All() {
			if i > 0 {
				b = append(b, ',')
			}
			i++
			b = appendJSONString(b, k)
			b = append(b, ':')
			b = appendJSON(b, item)
		}
		return append(b, '}')
	case *Element:
		if v == nil {
			return append(b, "null"...)
		}
		b = append(b, `{"type":`...)
		b = appendJSONString(b, v.Name)
		b = append(b, `,"props":`...)
		if v.Props == nil {
			b = append(b, "{}"...)
		} else {
			b = appendJSON(b, v.Props)
		}
		return append(b, '}')
	case *Plan:
		if v == nil {
			return append(b, "null"...)
		}
		b = append(b, `{"steps":`...)
		b = strconv.AppendInt(b, int64(v.Len()), 10)
		return append(b, '}')
	case Binding:
		b = append(b, `{"$binding":`...)
		b = appendJSONString(b, string(v))
		return append(b, '}')
	}
	return append(b, "null"...)
}

// appendJSONString quotes s as JSON.stringify does: unlike encoding/json it
// leaves <, >, &, U+2028 and U+2029 as they are.
func appendJSONString(b []byte, s string) []byte {
	const hex = "0123456789abcdef"
	b = append(b, '"')
	start := 0
	for i := range len(s) {
		c := s[i]
		if c >= 0x20 && c != '"' && c != '\\' {
			continue
		}
		b = append(b, s[start:i]...)
		switch c {
		case '"', '\\':
			b = append(b, '\\', c)
		case '\b':
			b = append(b, '\\', 'b')
		case '\f':
			b = append(b, '\\', 'f')
		case '\n':
			b = append(b, '\\', 'n')
		case '\r':
			b = append(b, '\\', 'r')
		case '\t':
			b = append(b, '\\', 't')
		default:
			b = append(b, '\\', 'u', '0', '0', hex[c>>4], hex[c&0xf])
		}
		start = i + 1
	}
	b = append(b, s[start:]...)
	return append(b, '"')
}
