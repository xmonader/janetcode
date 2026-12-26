package config

import (
	"encoding/json"
	"strings"
)

// retiredKeys are settings janetcode no longer has, each with what happens
// now in its place. A key listed here is ignored wherever it is still met
// (the config file, a managed policy, /config, --set), so a configuration
// written for an earlier release keeps working.
var retiredKeys = map[string]string{
	"lean_tools":             nowAlwaysOn,
	"conflict_exit":          nowAlwaysOn,
	"verify_baseline":        nowAlwaysOn,
	"hints":                  "it is always on, and /hints off silences one session",
	"proof_notes":            nowAlwaysOn,
	"quota_status":           "it is always on, and JANETCODE_OFFLINE stops it",
	"limit_resume":           nowAlwaysOn,
	"show_plan":              nowAlwaysOn,
	"envrc":                  "a fully trusted project's .envrc is always loaded",
	"keep_awake":             nowAlwaysOn,
	"thinking":               "janetcode chooses it by the model",
	"reasoning_replay":       "janetcode replays reasoning for the models and providers that need it",
	"read_blame":             nowAlwaysOn,
	"cold_prune":             nowAlwaysOn,
	"test_contrast":          nowAlwaysOn,
	"probe_ledger":           nowAlwaysOn,
	"cache_warming":          nowAlwaysOn,
	"cache_warming_interval": "the warm interval is fixed at four minutes",
	"localize_failures":      nowAlwaysOn,
	"plan_file":              nowAlwaysOn,
	"spec_review":            nowRemoved,
}

// What a retired setting's sentence ends with.
const (
	nowAlwaysOn = "it is always on"
	nowRemoved  = "the feature was removed"
)

// Gone is what ApplyKV returns for a retired key in place of a value:
// one sentence saying so. Nothing was changed and nothing is to be saved.
type Gone string

// Retired reports whether key was once a setting, and the sentence that
// says what happens now.
func Retired(key string) (Gone, bool) {
	key = strings.ToLower(strings.TrimSpace(key))
	now, ok := retiredKeys[key]
	if !ok {
		return "", false
	}
	return Gone(key + " is no longer a setting: " + now + "."), true
}

// dropRetired is data, a JSON object, without its retired keys, so the
// strict decoders accept it. Anything else is returned as it is, for the
// decoder to report.
func dropRetired(data []byte) []byte {
	var obj map[string]json.RawMessage
	if json.Unmarshal(data, &obj) != nil {
		return data
	}
	found := false
	for k := range obj {
		if _, ok := Retired(k); ok {
			delete(obj, k)
			found = true
		}
	}
	if !found {
		return data
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return data
	}
	return out
}
