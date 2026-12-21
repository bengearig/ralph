package planfile

import (
	"bytes"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"
)

const (
	delimiter   = "---"
	headingDesc = "## Description"
	headingAC   = "## Acceptance criteria"
)

// Encode returns the bytes of the plan file for r. The record is validated
// first, so no file that Decode refuses is written.
func Encode(r Record) ([]byte, error) {
	var (
		front any
		body  string
		has   bool
	)
	switch v := r.(type) {
	case Initiative:
		front, body, has = v, v.Brief, true
	case Milestone:
		v.DependsOn = slices.Sorted(slices.Values(v.DependsOn))
		front, body, has = v, v.Description, true
	case Task:
		front, body, has = v, joinTask(v.Description, v.AcceptanceCriteria), true
	case Note:
		front, body, has = v, v.Text, true
	case Document:
		front, body, has = v, v.Body, true
	case Card:
		front = v
	case Source:
		front = v
	case IDFile:
		v.Entries = sortedEntries(v.Entries)
		front = v
	default:
		return nil, fmt.Errorf("%w: cannot encode %T", ErrInvalid, r)
	}
	if err := r.(interface{ validate() error }).validate(); err != nil {
		return nil, err
	}
	node, err := frontNode(reflect.ValueOf(front))
	if err != nil {
		return nil, fmt.Errorf("encode %s front matter: %w", r.Kind(), err)
	}
	var buf bytes.Buffer
	buf.WriteString(delimiter + "\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(node); err != nil {
		return nil, fmt.Errorf("encode %s front matter: %w", r.Kind(), err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("encode %s front matter: %w", r.Kind(), err)
	}
	buf.WriteString(delimiter + "\n")
	if has {
		buf.WriteString("\n" + body + "\n")
	}
	return buf.Bytes(), nil
}

// Decode parses the plan file of the given kind. A file that does not follow
// the format is refused with an error naming the field at fault.
func Decode(kind Kind, data []byte) (Record, error) {
	front, rest, err := splitFile(data)
	if err != nil {
		return nil, err
	}
	var node yaml.Node
	if err := yaml.Unmarshal(front, &node); err != nil {
		return nil, fmt.Errorf("%w: front matter: %w", ErrInvalid, err)
	}
	if len(node.Content) == 0 {
		return nil, fmt.Errorf("%w: front matter is empty", ErrInvalid)
	}
	var (
		rec     Record
		target  any
		hasBody bool
	)
	switch kind {
	case KindInitiative:
		r := &Initiative{}
		rec, target, hasBody = r, r, true
	case KindMilestone:
		r := &Milestone{}
		rec, target, hasBody = r, r, true
	case KindTask:
		r := &Task{}
		rec, target, hasBody = r, r, true
	case KindNote:
		r := &Note{}
		rec, target, hasBody = r, r, true
	case KindDocument:
		r := &Document{}
		rec, target, hasBody = r, r, true
	case KindCard:
		r := &Card{}
		rec, target = r, r
	case KindSource:
		r := &Source{}
		rec, target = r, r
	case KindIDs:
		r := &IDFile{}
		rec, target = r, r
	default:
		return nil, fmt.Errorf("%w: unknown kind %q", ErrInvalid, kind)
	}
	if err := decodeStruct(node.Content[0], reflect.ValueOf(target).Elem(), ""); err != nil {
		return nil, err
	}
	body := ""
	if hasBody {
		if !strings.HasPrefix(rest, "\n") || !strings.HasSuffix(rest, "\n") || len(rest) < 2 {
			return nil, fmt.Errorf("%w: body must follow a blank line and end in a newline", ErrInvalid)
		}
		body = rest[1 : len(rest)-1]
	} else if rest != "" {
		return nil, fmt.Errorf("%w: a %s file has no body", ErrInvalid, kind)
	}
	switch r := target.(type) {
	case *Initiative:
		r.Brief = body
	case *Milestone:
		r.Description = body
	case *Task:
		if r.Description, r.AcceptanceCriteria, err = splitTask(body); err != nil {
			return nil, err
		}
	case *Note:
		r.Text = body
	case *Document:
		r.Body = body
	}
	if err := target.(interface{ validate() error }).validate(); err != nil {
		return nil, err
	}
	return reflect.ValueOf(rec).Elem().Interface().(Record), nil
}

// splitFile separates the front matter from what follows its closing delimiter.
func splitFile(data []byte) ([]byte, string, error) {
	s := string(data)
	if !strings.HasPrefix(s, delimiter+"\n") {
		return nil, "", fmt.Errorf("%w: file does not start with %q", ErrInvalid, delimiter)
	}
	s = s[len(delimiter)+1:]
	var front string
	switch {
	case strings.HasPrefix(s, delimiter+"\n"):
		front, s = "", s[len(delimiter)+1:]
	default:
		i := strings.Index(s, "\n"+delimiter+"\n")
		if i < 0 {
			return nil, "", fmt.Errorf("%w: front matter has no closing %q", ErrInvalid, delimiter)
		}
		front, s = s[:i+1], s[i+len(delimiter)+2:]
	}
	if strings.TrimSpace(front) == "" {
		return nil, "", fmt.Errorf("%w: front matter is empty", ErrInvalid)
	}
	return []byte(front), s, nil
}

var timeType = reflect.TypeFor[Time]()

// frontNode builds the node tree of a front matter value. The yaml package
// writes a multi-line string that starts with white space as a block scalar it
// cannot read back, so such a string is quoted instead.
func frontNode(v reflect.Value) (*yaml.Node, error) {
	n := &yaml.Node{}
	switch {
	case v.Kind() == reflect.Struct && v.Type() != timeType:
		n.Kind = yaml.MappingNode
		for i := range v.NumField() {
			tag := v.Type().Field(i).Tag.Get("yaml")
			if tag == "-" || tag == "" {
				continue
			}
			val, err := frontNode(v.Field(i))
			if err != nil {
				return nil, err
			}
			n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: tag}, val)
		}
	case v.Kind() == reflect.Slice:
		n.Kind = yaml.SequenceNode
		for i := range v.Len() {
			val, err := frontNode(v.Index(i))
			if err != nil {
				return nil, err
			}
			n.Content = append(n.Content, val)
		}
	case v.Kind() == reflect.String && strings.Contains(v.String(), "\n") && strings.TrimLeftFunc(v.String(), unicode.IsSpace) != v.String():
		n.Kind, n.Tag, n.Style, n.Value = yaml.ScalarNode, "!!str", yaml.DoubleQuotedStyle, v.String()
	default:
		if err := n.Encode(v.Interface()); err != nil {
			return nil, err
		}
	}
	return n, nil
}

// decodeStruct fills v from a mapping node, refusing unknown, repeated and
// missing keys and null values, and naming the field in every error.
func decodeStruct(n *yaml.Node, v reflect.Value, path string) error {
	name := func(key string) string {
		if path == "" {
			return key
		}
		return path + "." + key
	}
	if n.Kind != yaml.MappingNode {
		return fieldErr(strings.TrimSuffix(path, "."), "must be a mapping")
	}
	fields := map[string]int{}
	for i := range v.NumField() {
		if tag := v.Type().Field(i).Tag.Get("yaml"); tag != "-" && tag != "" {
			fields[tag] = i
		}
	}
	seen := map[string]*yaml.Node{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key := n.Content[i].Value
		if _, ok := fields[key]; !ok {
			return fieldErr(name(key), "unknown field")
		}
		if _, dup := seen[key]; dup {
			return fieldErr(name(key), "repeated field")
		}
		seen[key] = n.Content[i+1]
	}
	for i := range v.NumField() {
		tag := v.Type().Field(i).Tag.Get("yaml")
		if tag == "-" || tag == "" {
			continue
		}
		val, ok := seen[tag]
		if !ok {
			return fieldErr(name(tag), "missing field")
		}
		if val.Tag == "!!null" {
			return fieldErr(name(tag), "must have a value")
		}
		f := v.Field(i)
		switch {
		case f.Kind() == reflect.Struct && f.Type() != timeType:
			if err := decodeStruct(val, f, name(tag)); err != nil {
				return err
			}
		case f.Kind() == reflect.Slice && f.Type().Elem().Kind() == reflect.Struct:
			if val.Kind != yaml.SequenceNode {
				return fieldErr(name(tag), "must be a list")
			}
			out := reflect.MakeSlice(f.Type(), 0, len(val.Content))
			for _, item := range val.Content {
				e := reflect.New(f.Type().Elem()).Elem()
				if err := decodeStruct(item, e, name(tag)); err != nil {
					return err
				}
				out = reflect.Append(out, e)
			}
			if out.Len() > 0 {
				f.Set(out)
			}
		default:
			if err := val.Decode(f.Addr().Interface()); err != nil {
				return fieldErr(name(tag), "%s", strings.TrimPrefix(err.Error(), "yaml: "))
			}
			if f.Kind() == reflect.Slice && f.Len() == 0 {
				f.SetZero()
			}
		}
	}
	return nil
}

// escapeText writes one more backslash before a line that would otherwise be
// read as a task heading.
func escapeText(s string) string {
	return mapLines(s, func(l string) string {
		if isHeading(strings.TrimLeft(l, `\`)) {
			return `\` + l
		}
		return l
	})
}

func unescapeText(s string) string {
	return mapLines(s, func(l string) string {
		if t := strings.TrimLeft(l, `\`); t != l && isHeading(t) {
			return l[1:]
		}
		return l
	})
}

func isHeading(l string) bool { return l == headingDesc || l == headingAC }

func mapLines(s string, f func(string) string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = f(l)
	}
	return strings.Join(lines, "\n")
}

func joinTask(description, criteria string) string {
	return headingDesc + "\n\n" + escapeText(description) + "\n\n" + headingAC + "\n\n" + escapeText(criteria)
}

func splitTask(body string) (string, string, error) {
	const head = headingDesc + "\n\n"
	if !strings.HasPrefix(body, head) {
		return "", "", fmt.Errorf("%w: body must start with %q", ErrInvalid, headingDesc)
	}
	rest := body[len(head)-1:]
	const mid = "\n" + headingAC + "\n\n"
	i := strings.Index(rest, mid)
	if i < 2 || rest[i-1] != '\n' {
		return "", "", fmt.Errorf("%w: body lacks %q after a blank line", ErrInvalid, headingAC)
	}
	return unescapeText(rest[1 : i-1]), unescapeText(rest[i+len(mid):]), nil
}
