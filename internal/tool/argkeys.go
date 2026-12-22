package tool

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// FoldKeys gives a call's arguments one reading. Go decodes a struct field
// from a key in any case and lets the last of several win, while the
// permission rules, the approval prompt and the session log look keys up
// as written: {"command": "ls", "Command": "rm x"} was checked as ls and
// run as rm. A key that differs from one in schema only by case is renamed
// to it. Two keys that name the same field are an error, unless the schema
// itself declares both. Input that is not an object is returned as it is.
func FoldKeys(input, schema json.RawMessage) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(input))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return input, nil
	}
	var declared struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(schema, &declared) // no properties: nothing to rename to
	type arg struct {
		key string
		val json.RawMessage
	}
	var args []arg
	renamed := false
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
		if _, ok := declared.Properties[key]; !ok {
			for name := range declared.Properties {
				if strings.EqualFold(name, key) {
					key, renamed = name, true
					break
				}
			}
		}
		for _, a := range args {
			if !strings.EqualFold(a.key, key) {
				continue
			}
			_, first := declared.Properties[a.key]
			_, second := declared.Properties[key]
			if a.key == key || !first || !second {
				return nil, fmt.Errorf("the argument %q is given more than once", a.key)
			}
		}
		args = append(args, arg{key, val})
	}
	if !renamed {
		return input, nil
	}
	var out bytes.Buffer
	out.WriteByte('{')
	for i, a := range args {
		if i > 0 {
			out.WriteByte(',')
		}
		k, err := json.Marshal(a.key)
		if err != nil {
			return nil, err
		}
		out.Write(k)
		out.WriteByte(':')
		out.Write(a.val)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}
