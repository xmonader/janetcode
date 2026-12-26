package config

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"

	"github.com/xmonader/janetcode/internal/textfmt"
)

// strictBlocks are the config.json blocks that hold what a session may do
// and spend. A mistyped key inside one would silently loosen it, so the
// strict decoder keeps refusing it.
var strictBlocks = []string{"permissions", "egress", "spend"}

// guardKeys are the top-level keys that hold a session back. A key two
// edits from one of them is taken for a slip in it: skipped, "permisions"
// would drop every rule under it, so it is left for the decoder to refuse.
var guardKeys = append([]string{"sandbox", "protected_paths"}, strictBlocks...)

func nearGuard(key string) bool {
	return slices.ContainsFunc(guardKeys, func(g string) bool { return textfmt.Distance(strings.ToLower(key), g) <= 2 })
}

// dropUnknown is data, a config.json object, without the keys Config has no
// field for, and the names of those it took out, sorted. Data that is not
// one JSON object comes back as it is, for the decoder to report.
func dropUnknown(data []byte) ([]byte, []string) {
	var skipped []string
	out := prune(data, reflect.TypeOf(Config{}), "", &skipped)
	if len(skipped) == 0 {
		return data, nil
	}
	slices.Sort(skipped)
	return out, skipped
}

// prune takes the unknown keys out of v, a value that decodes into t. path
// is v's place in the file. A type that decodes itself is left alone.
func prune(v json.RawMessage, t reflect.Type, path string, skipped *[]string) json.RawMessage {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if reflect.PointerTo(t).Implements(reflect.TypeFor[json.Unmarshaler]()) {
		return v
	}
	switch t.Kind() {
	case reflect.Struct, reflect.Map:
		var obj map[string]json.RawMessage
		if json.Unmarshal(v, &obj) != nil || obj == nil {
			return v
		}
		n := len(*skipped)
		for k, val := range obj {
			var elem reflect.Type
			if t.Kind() == reflect.Map {
				elem = t.Elem()
			} else if elem = jsonField(t, k); elem == nil {
				if path == "" && nearGuard(k) {
					continue
				}
				delete(obj, k)
				*skipped = append(*skipped, path+k)
				continue
			}
			if path == "" && slices.ContainsFunc(strictBlocks, func(b string) bool { return strings.EqualFold(b, k) }) {
				continue
			}
			obj[k] = prune(val, elem, path+k+".", skipped)
		}
		return remarshal(v, obj, n != len(*skipped))
	case reflect.Slice:
		var list []json.RawMessage
		if json.Unmarshal(v, &list) != nil {
			return v
		}
		n := len(*skipped)
		for i := range list {
			list[i] = prune(list[i], t.Elem(), path, skipped)
		}
		return remarshal(v, list, n != len(*skipped))
	}
	return v
}

// remarshal is v, or pruned written out again when something was taken
// from it.
func remarshal(v json.RawMessage, pruned any, changed bool) json.RawMessage {
	if !changed {
		return v
	}
	out, err := json.Marshal(pruned)
	if err != nil {
		return v
	}
	return out
}

// jsonField is the type of the field of struct t that encoding/json fills
// from key, or nil when there is none.
func jsonField(t reflect.Type, key string) reflect.Type {
	var folded reflect.Type
	for _, f := range reflect.VisibleFields(t) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "-" || f.Anonymous && name == "" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		if name == key {
			return f.Type
		}
		if folded == nil && strings.EqualFold(name, key) {
			folded = f.Type
		}
	}
	return folded
}
