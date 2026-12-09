package status

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Shape is what Decode found wrong with the shape of a status block.
type Shape struct {
	// Wrong has a problem for each value of the wrong type, named by its
	// path in the block: `decisions[1]: a string, where kingpin reads an
	// object: {"decision": "...", "why": "..."}`.
	Wrong []string
	// Unread has a note for each object with fields kingpin does not read:
	// `work[1]: kingpin does not read "owner" or "title"; it reads "piece",
	// "by" and "why"`.
	Unread []string
}

// Problems puts a status's problems together: its values of the wrong type
// first, then what the status's own checks found, and then, when there is a
// problem, the fields kingpin does not read. Such a field is no problem in
// itself, and a status that is otherwise valid is taken as it is. Beside a
// problem it may be the cause: a field the worker named in its own words, so
// that kingpin finds the field it reads empty.
func (s Shape) Problems(checks []string) []string {
	p := append(slices.Clip(s.Wrong), checks...)
	if len(p) > 0 {
		p = append(p, s.Unread...)
	}
	return p
}

// Decode reads the status block into v, a pointer to a status's struct. A
// value of the wrong type is skipped, as json.Unmarshal skips it, and the rest
// of the block is still read, so that the status's own checks run on the rest:
// a worker hears of every problem in one correction. json.Unmarshal names only
// the first value it skips, so the block is walked against v's type for all of
// them. The walk also finds the fields kingpin does not read.
func (r Reply) Decode(v any) Shape {
	err := json.Unmarshal(r.Raw, v)
	w := walk{top: r.Name}
	var block any
	d := json.NewDecoder(bytes.NewReader(r.Raw))
	d.UseNumber()
	if d.Decode(&block) == nil {
		w.value("", block, reflect.TypeOf(v).Elem())
	}
	shape := Shape{Unread: w.unread}
	switch {
	case err == nil:
	case len(w.wrong) == 0:
		// The walk found nothing that json.Unmarshal did: say what it says.
		shape.Wrong = []string{fmt.Sprintf("the %s status does not have the required shape: %v", r.Name, err)}
	default:
		shape.Wrong = w.wrong
	}
	return shape
}

// walk checks a value decoded from a status block against the type that
// json.Unmarshal reads it into, by json.Unmarshal's rules: an object's key
// names a field in any case, and null is a value of every type. No status
// embeds a struct or has a map, so the walk follows no rule for either.
type walk struct {
	top    string // the status's name, which names the block's top level
	wrong  []string
	unread []string
}

// value checks v, at path in the block, against type t.
func (w *walk) value(path string, v any, t reflect.Type) {
	if v == nil {
		return
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	ok := true
	switch t.Kind() {
	case reflect.String:
		_, ok = v.(string)
	case reflect.Bool:
		_, ok = v.(bool)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, isNumber := v.(json.Number)
		_, err := strconv.ParseInt(string(n), 10, t.Bits())
		ok = isNumber && err == nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, isNumber := v.(json.Number)
		_, err := strconv.ParseUint(string(n), 10, t.Bits())
		ok = isNumber && err == nil
	case reflect.Float32, reflect.Float64:
		_, ok = v.(json.Number)
	case reflect.Slice:
		var items []any
		if items, ok = v.([]any); ok {
			for i, item := range items {
				w.value(fmt.Sprintf("%s[%d]", path, i+1), item, t.Elem())
			}
		}
	case reflect.Struct:
		var obj map[string]any
		if obj, ok = v.(map[string]any); ok {
			w.object(path, obj, t)
		}
	}
	if !ok {
		w.wrong = append(w.wrong, fmt.Sprintf("%s: %s, where kingpin reads %s", path, given(v), want(t)))
	}
}

// object checks obj, at path in the block, against the fields of struct type
// t, in the order of the fields, and notes the keys that name none of them.
func (w *walk) object(path string, obj map[string]any, t reflect.Type) {
	keys := slices.Sorted(maps.Keys(obj))
	fs := fields(t)
	read := map[string]bool{}
	for _, f := range fs {
		for _, k := range keys {
			if strings.EqualFold(k, f.name) {
				read[k] = true
				w.value(join(path, f.name), obj[k], f.typ)
			}
		}
	}
	var unread []string
	for _, k := range keys {
		if !read[k] {
			unread = append(unread, k)
		}
	}
	if len(unread) == 0 {
		return
	}
	names := make([]string, len(fs))
	for i, f := range fs {
		names[i] = f.name
	}
	at := path
	if at == "" {
		at = w.top
	}
	w.unread = append(w.unread, fmt.Sprintf("%s: kingpin does not read %s; it reads %s", at, quoted(unread, "or"), quoted(names, "and")))
}

// quoted names words in quotes, as a list in a sentence: `"a", "b" or "c"`.
func quoted(words []string, conj string) string {
	q := make([]string, len(words))
	for i, w := range words {
		q[i] = strconv.Quote(w)
	}
	if len(q) < 2 {
		return strings.Join(q, "")
	}
	return strings.Join(q[:len(q)-1], ", ") + " " + conj + " " + q[len(q)-1]
}

// field is a field of a status's struct, by its name in the block.
type field struct {
	name string
	typ  reflect.Type
}

// fields lists the fields of struct type t that json.Unmarshal fills.
func fields(t reflect.Type) []field {
	var out []field
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		out = append(out, field{name, f.Type})
	}
	return out
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// given names a JSON value's kind, as a worker is told it.
func given(v any) string {
	switch v := v.(type) {
	case string:
		return "a string"
	case json.Number:
		return "the number " + string(v)
	case bool:
		return strconv.FormatBool(v)
	case []any:
		return "a list"
	case map[string]any:
		return "an object"
	}
	return "a value"
}

// want names what kingpin reads for a value of type t. For an object, or a
// list of them, it gives an example with each field, so that a worker whose
// session no longer holds the prompt's example has one.
func want(t reflect.Type) string {
	switch t.Kind() {
	case reflect.String:
		return "a string"
	case reflect.Bool:
		return "true or false"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "a whole number"
	case reflect.Float32, reflect.Float64:
		return "a number"
	case reflect.Slice:
		return "a list: " + example(t)
	case reflect.Struct:
		return "an object: " + example(t)
	}
	return "another kind of value"
}

// example is a value of type t, written as the prompts write one.
func example(t reflect.Type) string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.String:
		return `"..."`
	case reflect.Bool:
		return "true"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "1"
	case reflect.Float32, reflect.Float64:
		return "1.5"
	case reflect.Slice:
		return "[" + example(t.Elem()) + "]"
	case reflect.Struct:
		var b strings.Builder
		b.WriteString("{")
		for i, f := range fields(t) {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%q: %s", f.name, example(f.typ))
		}
		b.WriteString("}")
		return b.String()
	}
	return "null"
}
