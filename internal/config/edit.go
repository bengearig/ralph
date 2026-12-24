package config

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/bengearig/ralph/internal/domain"
)

const remoteKey = "remote"

// Setting is a key of the remote settings, without its prefix, and its value.
type Setting struct{ Key, Value string }

// FileRemote returns the remote settings a config file holds itself, keyed
// without their prefix. Unset and null ones are left out.
func FileRemote(data []byte) (map[string]string, error) {
	doc, err := fileValues(data)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	nested, _ := doc[remoteKey].(map[string]any)
	for k, v := range nested {
		if v != nil {
			out[k] = fmt.Sprint(v)
		}
	}
	for k, v := range doc {
		if name, ok := strings.CutPrefix(k, remoteKey+delim); ok && v != nil {
			out[name] = fmt.Sprint(v)
		}
	}
	return out, nil
}

// SetRemote returns the config file with the remote settings changed and every
// other line, comments included, as it was. It returns an error wrapping
// domain.ErrInvalid for a file it cannot change that way.
func SetRemote(data []byte, settings []Setting) ([]byte, error) {
	want, err := fileValues(data)
	if err != nil {
		return nil, err
	}
	for _, s := range settings {
		unsupported := fmt.Errorf("%w: cannot set %s.%s without disturbing the rest of the config file; set it there by hand",
			domain.ErrInvalid, remoteKey, s.Key)
		if dotted := remoteKey + delim + s.Key; want[dotted] != nil {
			if fmt.Sprint(want[dotted]) == s.Value {
				continue
			}
			want[dotted] = s.Value
		} else {
			nested, ok := want[remoteKey].(map[string]any)
			if !ok && want[remoteKey] != nil {
				return nil, unsupported
			}
			if v, set := nested[s.Key]; set && v != nil && fmt.Sprint(v) == s.Value {
				continue
			}
			nested = maps.Clone(nested)
			if nested == nil {
				nested = map[string]any{}
			}
			nested[s.Key] = s.Value
			want[remoteKey] = nested
		}
		if data, err = setLine(data, s); err != nil {
			return nil, unsupported
		}
		// The edit works on lines, so what it made is read back.
		if got, err := fileValues(data); err != nil || !reflect.DeepEqual(got, want) {
			return nil, unsupported
		}
	}
	return data, nil
}

func fileValues(data []byte) (map[string]any, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%w: parsing the config file: %w", domain.ErrInvalid, err)
	}
	if doc == nil {
		doc = map[string]any{}
	}
	return doc, nil
}

var errLayout = errors.New("unsupported layout")

// setLine replaces the line that sets the key, or adds one.
func setLine(data []byte, s Setting) ([]byte, error) {
	encoded, err := yaml.Marshal(s.Value)
	if err != nil {
		return nil, err
	}
	value := strings.TrimSuffix(string(encoded), "\n")
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	var root *yaml.Node
	if len(doc.Content) > 0 && doc.Content[0].Tag != "!!null" {
		root = doc.Content[0]
		if root.Kind != yaml.MappingNode || root.Style&yaml.FlowStyle != 0 {
			return nil, errLayout
		}
	}
	lines := slices.DeleteFunc(strings.SplitAfter(string(data), "\n"), func(l string) bool { return l == "" })
	eol := "\n"
	if strings.Contains(string(data), "\r\n") {
		eol = "\r\n"
	}
	insert := func(after, column int, text ...string) []byte {
		if after > 0 && !strings.HasSuffix(lines[after-1], "\n") {
			lines[after-1] += eol
		}
		for i := range text {
			text[i] = strings.Repeat(" ", column) + text[i] + eol
		}
		return []byte(strings.Join(slices.Insert(lines, after, text...), ""))
	}
	replace := func(key *yaml.Node) ([]byte, error) {
		line, err := replaceValue(lines[key.Line-1], key.Column, value)
		if err != nil {
			return nil, err
		}
		lines[key.Line-1] = line
		return []byte(strings.Join(lines, "")), nil
	}

	if key, _ := pair(root, remoteKey+delim+s.Key); key != nil {
		return replace(key)
	}
	section, nested := pair(root, remoteKey)
	if section == nil {
		column := 0
		if root != nil && len(root.Content) > 0 {
			column = root.Content[0].Column - 1
		}
		return insert(len(lines), column, remoteKey+":", "  "+s.Key+": "+value), nil
	}
	switch {
	case nested.Kind == yaml.MappingNode && nested.Style&yaml.FlowStyle == 0:
		if key, _ := pair(nested, s.Key); key != nil {
			return replace(key)
		}
		last := section.Line
		for _, n := range nested.Content {
			last = max(last, n.Line)
		}
		return insert(last, nested.Content[0].Column-1, s.Key+": "+value), nil
	case nested.Kind == yaml.ScalarNode && nested.Tag == "!!null" && nested.Value == "":
		return insert(section.Line, section.Column+1, s.Key+": "+value), nil
	}
	return nil, errLayout
}

// pair returns the key and value nodes of a mapping's entry, or nils.
func pair(mapping *yaml.Node, name string) (key, value *yaml.Node) {
	if mapping == nil {
		return nil, nil
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == name {
			return mapping.Content[i], mapping.Content[i+1]
		}
	}
	return nil, nil
}

// replaceValue changes the value on the line of a key that starts at the 1-based
// column, keeping the line's comment and ending.
func replaceValue(line string, column int, value string) (string, error) {
	body := strings.TrimRight(line, "\r\n")
	ending := line[len(body):]
	runes := []rune(body)
	if column-1 > len(runes) {
		return "", errLayout
	}
	start := len(string(runes[:column-1]))
	colon := strings.Index(body[start:], ":")
	if colon < 0 {
		return "", errLayout
	}
	head, rest := body[:start+colon+1], body[start+colon+1:]
	old := strings.TrimLeft(rest, " \t")
	space := rest[:len(rest)-len(old)]
	if space == "" {
		space = " "
	}
	var comment string
	switch {
	case old == "":
	case old[0] == '#':
		comment = " " + old
	case old[0] == '"' || old[0] == '\'':
		end := closingQuote(old)
		if end < 0 {
			return "", errLayout
		}
		comment = old[end+1:]
	default:
		if i := strings.Index(old, " #"); i >= 0 {
			comment = old[len(strings.TrimRight(old[:i], " \t")):]
		} else if i := strings.Index(old, "\t#"); i >= 0 {
			comment = old[len(strings.TrimRight(old[:i], " \t")):]
		}
	}
	return head + space + value + comment + ending, nil
}

// closingQuote returns the index of the quote that ends the scalar s starts
// with, or -1.
func closingQuote(s string) int {
	quote := s[0]
	for i := 1; i < len(s); i++ {
		switch {
		case quote == '"' && s[i] == '\\':
			i++
		case s[i] != quote:
		case quote == '\'' && i+1 < len(s) && s[i+1] == '\'':
			i++
		default:
			return i
		}
	}
	return -1
}
