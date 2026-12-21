package planfile

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Field is one mergeable field of a record, with its value as text.
type Field struct {
	Name  string
	Value string
}

// Fields returns the mergeable fields of r, which is a record value as Decode
// returns it: every front matter and body field except those that make its
// stable ID and key, in the order the record declares them. A list is its
// sorted entries, one per line; a zero time or pull request is empty.
func Fields(r Record) []Field {
	v := reflect.ValueOf(r)
	var out []Field
	for i := range v.NumField() {
		if name, ok := fieldName(v.Type().Field(i)); ok {
			out = append(out, Field{Name: name, Value: fieldText(v.Field(i))})
		}
	}
	return out
}

// WithFields returns a copy of base with the named fields replaced, reading
// each value as Fields writes it. The result is not validated; Encode does that.
func WithFields(base Record, fields []Field) (Record, error) {
	src := reflect.ValueOf(base)
	if src.Kind() != reflect.Struct {
		return nil, fmt.Errorf("%w: cannot replace fields of %T", ErrInvalid, base)
	}
	out := reflect.New(src.Type()).Elem()
	out.Set(src)
	index := map[string]int{}
	for i := range src.NumField() {
		if name, ok := fieldName(src.Type().Field(i)); ok {
			index[name] = i
		}
	}
	for _, f := range fields {
		i, ok := index[f.Name]
		if !ok {
			return nil, fieldErr(f.Name, "a %s has no such mergeable field", base.Kind())
		}
		if err := setText(out.Field(i), f.Value); err != nil {
			return nil, fieldErr(f.Name, "%v", err)
		}
	}
	return out.Interface().(Record), nil
}

func fieldName(f reflect.StructField) (string, bool) {
	plan, front := f.Tag.Get("plan"), f.Tag.Get("yaml")
	switch {
	case plan == "key":
		return "", false
	case front == "-":
		return plan, true
	}
	return front, true
}

func fieldText(v reflect.Value) string {
	switch x := v.Interface().(type) {
	case Time:
		return x.text()
	case PullRequest:
		if x == (PullRequest{}) {
			return ""
		}
		// Marshalling strings and an int cannot fail.
		data, _ := json.Marshal(x)
		return string(data)
	case []string:
		return strings.Join(slices.Sorted(slices.Values(x)), "\n")
	case []IDEntry:
		lines := make([]string, len(x))
		for i, e := range sortedEntries(x) {
			lines[i] = string(e.Kind) + " " + e.Display + " " + e.StableID
		}
		return strings.Join(lines, "\n")
	}
	if v.Kind() == reflect.String {
		return v.String()
	}
	return fmt.Sprint(v.Interface())
}

func setText(v reflect.Value, s string) error {
	switch v.Interface().(type) {
	case Time:
		t, err := parseTime(s)
		if err != nil {
			return err
		}
		v.Set(reflect.ValueOf(t))
		return nil
	case PullRequest:
		var p PullRequest
		if s != "" {
			if err := json.Unmarshal([]byte(s), &p); err != nil {
				return fmt.Errorf("%q is not a pull request: %w", s, err)
			}
		}
		v.Set(reflect.ValueOf(p))
		return nil
	case []string:
		var list []string
		if s != "" {
			list = strings.Split(s, "\n")
		}
		v.Set(reflect.ValueOf(list))
		return nil
	case []IDEntry:
		var entries []IDEntry
		if s != "" {
			for _, line := range strings.Split(s, "\n") {
				p := strings.Split(line, " ")
				if len(p) != 3 {
					return fmt.Errorf("%q is not an ID entry", line)
				}
				entries = append(entries, IDEntry{Kind: Kind(p[0]), Display: p[1], StableID: p[2]})
			}
		}
		v.Set(reflect.ValueOf(entries))
		return nil
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(s)
	case reflect.Bool:
		b, err := strconv.ParseBool(s)
		if err != nil {
			return fmt.Errorf("%q is not a boolean", s)
		}
		v.SetBool(b)
	case reflect.Int:
		n, err := strconv.Atoi(s)
		if err != nil {
			return fmt.Errorf("%q is not an integer", s)
		}
		v.SetInt(int64(n))
	default:
		return fmt.Errorf("unsupported field type %s", v.Type())
	}
	return nil
}
