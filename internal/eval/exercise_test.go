package eval

import (
	"bytes"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/session"
)

// arm is runs runs of one task each, the first fired of which logged e.
func arm(runs, fired int, e session.Event) []Result {
	var out []Result
	for i := range runs {
		r := Result{Name: string(rune('a' + i)), Passed: true, Events: []session.Event{{Type: session.TypeTurnStart}}}
		if i < fired {
			r.Events = append(r.Events, e)
		}
		out = append(out, r)
	}
	return out
}

func compared(base, cur File) string {
	c := Compare(base.Results, cur.Results)
	c.Exercise = Exercised(base, cur)
	var b bytes.Buffer
	WriteComparison(&b, c)
	return b.String()
}

func TestComparisonSaysHowOftenTheFeatureFired(t *testing.T) {
	note := session.Event{Type: session.TypeNotice, Name: "testcontrast", IsError: true}
	on := &Toggles{On: []string{"test_contrast"}}
	base := File{Toggles: &Toggles{}, Results: arm(24, 0, note)}

	got := compared(base, File{Toggles: on, Results: arm(24, 1, note)})
	for _, want := range []string{"not exercised: fired in 1 of 24 runs", "base 0 of 24 runs, 0 of 24 tasks · current 1 of 24 runs, 1 of 24 tasks"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	got = compared(base, File{Toggles: on, Results: arm(24, 9, note)})
	if strings.Contains(got, "not exercised") || !strings.Contains(got, "current 9 of 24 runs") {
		t.Errorf("a feature that fired often:\n%s", got)
	}
	// A cleared finding is not a firing.
	got = compared(base, File{Toggles: on, Results: arm(24, 3, session.Event{Type: session.TypeNotice, Name: "testcontrast"})})
	if !strings.Contains(got, "fired in 0 of 24 runs") {
		t.Errorf("cleared events counted:\n%s", got)
	}
}

func TestAFeatureWithNoTraceIsUnknown(t *testing.T) {
	base := File{Toggles: &Toggles{}, Results: arm(3, 0, session.Event{})}
	got := compared(base, File{Toggles: &Toggles{On: []string{"context_meter"}}, Results: arm(3, 0, session.Event{})})
	if !strings.Contains(got, "context_meter fired: unknown") || strings.Contains(got, "of 3 runs") {
		t.Errorf("got:\n%s", got)
	}
	// Nor can a file that kept no logs be counted.
	bare := File{Toggles: &Toggles{On: []string{"test_contrast"}}, Results: []Result{{Name: "a"}}}
	if got := compared(base, bare); !strings.Contains(got, "test_contrast fired: unknown") {
		t.Errorf("got:\n%s", got)
	}
}

func TestUnderTest(t *testing.T) {
	for name, tc := range map[string]struct {
		base, cur File
		want      string
	}{
		"older files, a switch":    {File{}, File{Variant: "off:testledger,probes"}, "probe_ledger test_ledger"},
		"older files, a label":     {File{Variant: "baseline"}, File{Variant: "test_contrast"}, "test_contrast"},
		"the same switch in both":  {File{Variant: "off:inline"}, File{Variant: "off:inline,testledger"}, "test_ledger"},
		"recorded, under a label":  {File{Variant: "a", Toggles: &Toggles{}}, File{Variant: "b", Toggles: &Toggles{Off: []string{"testcontrast"}}}, "test_contrast"},
		"another model, no switch": {File{Variant: "glm"}, File{Variant: "kimi"}, ""},
	} {
		if got := strings.Join(UnderTest(tc.base, tc.cur), " "); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
