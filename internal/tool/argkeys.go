package tool

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// FoldKeys gives a call's arguments one reading. Go decodes a struct field
// from a key in any case and lets the last of several win, while the
// permission rules, the hooks, the approval prompt and the session log look
// keys up as written: {"command": "ls", "Command": "rm x"} was checked as
// ls and run as rm. A key that differs from one in schema only by case is
// renamed to it. Two keys that name the same field are an error, unless the
// schema itself declares both. The same holds inside the arguments whose
// own fields schema declares, such as the items of edits. Input that is not
// an object is returned as it is.
func FoldKeys(input, schema json.RawMessage) (json.RawMessage, error) {
	var sc argSchema
	_ = json.Unmarshal(schema, &sc) // nothing declared: nothing to rename to
	return foldObject(input, &sc)
}

// argSchema is the part of a JSON schema that says which keys exist.
type argSchema struct {
	Type       any                   `json:"type"`
	Properties map[string]*argSchema `json:"properties"`
	Items      *argSchema            `json:"items"`
}

// UnmarshalJSON reads what it can: a schema may be true, or hold a list
// where an object is usual, and then it declares no keys.
func (s *argSchema) UnmarshalJSON(data []byte) error {
	type plain argSchema
	var p plain
	if json.Unmarshal(data, &p) == nil {
		*s = argSchema(p)
	}
	return nil
}

// foldValue is foldObject for a value that may also be a list of objects,
// or either of them sent as a string, which decode unquotes.
func foldValue(val json.RawMessage, sc *argSchema) (json.RawMessage, error) {
	if sc == nil || len(val) == 0 {
		return val, nil
	}
	if val[0] == '"' && (sc.Type == "array" || sc.Type == "object") {
		var inner string
		if json.Unmarshal(val, &inner) != nil {
			return val, nil
		}
		inner = strings.TrimSpace(inner)
		if inner == "" || (inner[0] != '[' && inner[0] != '{') || !json.Valid([]byte(inner)) {
			return val, nil
		}
		folded, err := foldValue(json.RawMessage(inner), sc)
		if err != nil || string(folded) == inner {
			return val, err
		}
		return folded, nil
	}
	switch val[0] {
	case '{':
		if len(sc.Properties) == 0 {
			return val, nil // free-form: its keys are data
		}
		return foldObject(val, sc)
	case '[':
		if sc.Items == nil {
			return val, nil
		}
		var items []json.RawMessage
		if json.Unmarshal(val, &items) != nil {
			return val, nil
		}
		changed := false
		for i, it := range items {
			folded, err := foldValue(it, sc.Items)
			if err != nil {
				return nil, err
			}
			changed = changed || !bytes.Equal(folded, it)
			items[i] = folded
		}
		if !changed {
			return val, nil
		}
		return joinRaw('[', ']', items), nil
	}
	return val, nil
}

func joinRaw(open, end byte, parts []json.RawMessage) json.RawMessage {
	out := append([]byte{open}, bytes.Join(rawBytes(parts), []byte{','})...)
	return append(out, end)
}

func rawBytes(parts []json.RawMessage) [][]byte {
	out := make([][]byte, len(parts))
	for i, p := range parts {
		out[i] = p
	}
	return out
}

func foldObject(input json.RawMessage, sc *argSchema) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(input))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return input, nil
	}
	var keys []string
	var fields []json.RawMessage
	changed := false
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return input, nil
		}
		key, _ := tok.(string)
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return input, nil
		}
		if _, ok := sc.Properties[key]; !ok {
			for name := range sc.Properties {
				if strings.EqualFold(name, key) {
					key, changed = name, true
					break
				}
			}
		}
		for _, k := range keys {
			_, first := sc.Properties[k]
			_, second := sc.Properties[key]
			if k == key || strings.EqualFold(k, key) && !(first && second) {
				return nil, fmt.Errorf("the argument %q is given more than once", k)
			}
		}
		folded, err := foldValue(val, sc.Properties[key])
		if err != nil {
			return nil, err
		}
		changed = changed || !bytes.Equal(folded, val)
		name, err := json.Marshal(key)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
		fields = append(fields, append(append(name, ':'), folded...))
	}
	if !changed {
		return input, nil
	}
	return joinRaw('{', '}', fields), nil
}
