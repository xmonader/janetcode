package tool

import (
	"context"
	"strings"
	"testing"
)

func TestServerTimeoutHint(t *testing.T) {
	cases := []struct {
		name, command, output string
		jobs                  bool
		want                  bool
	}{
		{"banner in output", "./run.sh", "Serving HTTP on 0.0.0.0 port 8000", true, true},
		{"listening line", "node app.js", "server listening on :3000", true, true},
		{"flask banner", "python app.py", " * Running on http://127.0.0.1:5000", true, true},
		{"runserver command", "python manage.py runserver", "", true, true},
		{"uvicorn command", "uvicorn app:app --reload", "", true, true},
		{"npm run dev", "npm run dev", "", true, true},
		{"watch flag", "tsc --watch", "", true, true},
		{"plain slow command", "sleep 600", "", true, false},
		{"slow build", "make all", "compiling...\n", true, false},
		{"prose that mentions running", "make test", "tests are running on 4 workers", true, false},
		{"no jobs tool in session", "npm run dev", "", false, false},
	}
	for _, c := range cases {
		got := serverTimeoutHint(c.command, c.output, c.jobs)
		if (got != "") != c.want {
			t.Errorf("%s: hint = %q, want hint=%v", c.name, got, c.want)
		}
		if got != "" && (!strings.Contains(got, "background: true") || !strings.Contains(got, "job tool")) {
			t.Errorf("%s: hint does not point at background and the job tool: %q", c.name, got)
		}
	}
}

func TestBashTimeoutOfServerPointsAtJobs(t *testing.T) {
	b := Bash{Root: t.TempDir(), Jobs: &Jobs{Dir: t.TempDir()}}
	out, err := b.Run(context.Background(), raw(`{"command":"echo 'Serving HTTP on 0.0.0.0 port 8000'; sleep 30","timeout_ms":300}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "timed out") || !strings.Contains(out, "background: true") {
		t.Fatalf("server timeout: %q", out)
	}
	// A plain timeout keeps its old text exactly.
	out, err = b.Run(context.Background(), raw(`{"command":"sleep 30","timeout_ms":300}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "timed out") || strings.Contains(out, "background") {
		t.Fatalf("plain timeout: %q", out)
	}
}
