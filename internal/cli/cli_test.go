package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imranbru99/praisonai-alternative-source-code/examples"
)

type shell struct {
	t        *testing.T
	env      map[string]string
	dir      string
	out, err bytes.Buffer
}

func newShell(t *testing.T) *shell {
	s := &shell{t: t, env: map[string]string{}, dir: t.TempDir()}
	t.Chdir(s.dir)
	fs, _ := examples.FS.ReadDir(".")
	for _, f := range fs {
		b, _ := examples.FS.ReadFile(f.Name())
		s.file(f.Name(), string(b))
	}
	return s
}

func (s *shell) file(n, text string) {
	if err := os.WriteFile(n, []byte(text), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *shell) do(want int, args ...string) string {
	s.t.Helper()
	s.out.Reset()
	s.err.Reset()
	t := &tool{&s.out, &s.err, func(k string) string { return s.env[k] }, func() time.Time { return time.Date(2026, 5, 11, 12, 0, 0, 0, time.UTC) }}
	if got := t.main(args); got != want {
		s.t.Fatalf("%v ended with %d, wanted %d\n%s%s", args, got, want, &s.out, &s.err)
	}
	return s.out.String() + s.err.String()
}

func (s *shell) has(text string, want ...string) {
	s.t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			s.t.Errorf("not there: %s\n%s", w, text)
		}
	}
}

func TestWithoutModel(t *testing.T) {
	s := newShell(t)
	all := []string{"harbour-digest.yaml", "overdue-invoices.yaml", "visitor-questions.yaml", "notice-to-crews.yaml"}
	s.do(0, append([]string{"check"}, all...)...)
	s.do(0, append([]string{"format", "-check"}, all...)...)
	s.has(s.do(0, append([]string{"test"}, all...)...), "ok    harbour-digest.yaml: a week with late ships")
	out := s.do(0, "run", "overdue-invoices.yaml", "-input", "days=8")
	s.has(out, "4 invoices, 1712.15 together, 1746.39 with the fee of 2 percent.", "Overdue for more than 8 days, 2026-05-11", "saved out/overdue.md")
	if b, _ := os.ReadFile("out/overdue.md"); !strings.Contains(string(b), "Blue Anchor Ferries,1326.9") {
		t.Error(string(b))
	}
	s.has(s.do(1, "run", "overdue-invoices.yaml", "-input", "days=x"), "has to be a number")
	s.has(s.do(1, "run", "overdue-invoices.yaml", "-input", "day=3"), "Did you mean “days”?")
	s.has(s.do(1, "run", "harbour-digest.yaml"), "no model is connected")
	s.has(s.do(0, "plan", "harbour-digest.yaml"), "Stage 1", "digest (line", "only when tasks.late.count > 0", "⟨tasks.late.result⟩", "The most this run can cost is its limit of $0.40.")
	s.has(s.do(0, "plan", "overdue-invoices.yaml"), "costs nothing")
	s.has(s.do(1, "run", "-continue", "overdue-invoices.yaml"), "there is no unfinished run")
	s.file("bad.yaml", "sheet: X\ntaks:\n  a: {text: b}\n")
	s.has(s.do(1, "check", "bad.yaml"), "bad.yaml:2:1 error: “taks” is not known in the file. Did you mean “tasks”?")
	s.do(1, "format", "bad.yaml")
	s.do(2, "check")
	s.do(2, "nothing")
	s.file("loose.yaml", "sheet:   X\ntasks: {a: {text:   'b'}}\n")
	s.do(1, "format", "-check", "loose.yaml")
	s.do(0, "format", "loose.yaml")
	s.do(0, "format", "-check", "loose.yaml")
	b, _ := os.ReadFile("harbour-digest.yaml")
	s.file("new.yaml", strings.Replace(string(b), "cost: 0.40", "cost: 0.90", 1))
	s.has(s.do(1, "diff", "-strict", "harbour-digest.yaml", "new.yaml"), "+ MORE One run may cost up to $0.90 instead of $0.40. (line")
	s.has(s.do(0, "diff", "-strict", "new.yaml", "harbour-digest.yaml"), "- less One run may only cost up to $0.40")
	var x any
	if err := json.Unmarshal([]byte(s.do(0, "schema")), &x); err != nil {
		t.Error(err)
	}
	s.file("theirs.yaml", "framework: crewai\ntopic: tides\nroles:\n  a:\n    role: R\n    goal: G\n    tasks:\n      t:\n        description: On {topic}.\n")
	s.has(s.do(0, "import", "theirs.yaml", "ours.yaml"), "theirs.yaml:1 left out")
	s.do(0, "check", "ours.yaml")
	s.do(1, "import", "theirs.yaml", "ours.yaml") // never over a file
}

func TestPapersStayInTheFolder(t *testing.T) {
	s := newShell(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(s.dir), "outside.csv"), []byte("a\n1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink("../outside.csv", "inside.csv")
	s.file("x.yaml", "sheet: X\ntasks:\n  a: {use: read_text, with: {paper: inside.csv}}\n")
	s.has(s.do(1, "run", "x.yaml"), "cannot be opened")
	s.file("x.yaml", "sheet: X\ntasks:\n  a: {use: read_text, with: {paper: not-there.csv}}\n")
	s.has(s.do(1, "run", "x.yaml"), "not beside the sheet")
}

const three = "sheet: Three\nlimits: {cost: 0.50, at_once: 1}\nagents:\n  a: {role: r, goal: g}\ntasks:\n  one: {agent: a, do: first}\n  two: {agent: a, do: \"second {{ tasks.one.result }}\"}\n  three: {agent: a, do: \"third {{ tasks.two.result }}\", save: end.md}\n"

func TestRunGoesOn(t *testing.T) {
	s := newShell(t)
	var n atomic.Int64
	var mode atomic.Value
	mode.Store("400")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 2 {
			if mode.Load() == "cut" {
				c, _, _ := w.(http.Hijacker).Hijack()
				_ = c.Close()
				return
			}
			w.WriteHeader(400)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"text"}}],"usage":{"prompt_tokens":1000,"completion_tokens":500}}`)
	}))
	defer srv.Close()
	s.env = map[string]string{"LLM_BASE_URL": srv.URL, "LLM_MODEL": "m", "LLM_API_KEY": "key-that-stays-out"}
	s.file("three.yaml", three)
	s.has(s.do(1, "run", "three.yaml"), "Set LLM_PRICE_IN")
	s.env["LLM_PRICE_IN"], s.env["LLM_PRICE_OUT"] = "1", "2"
	s.has(s.do(1, "run", "three.yaml"), "failed: “two” (line 7): The model service answered with status 400.", "What is finished is kept.")
	s.file("three.yaml", strings.Replace(three, "third", "fourth", 1))
	s.has(s.do(0, "run", "-continue", "three.yaml"), "has changed since", "3 requests, $0.006", "saved out/end.md")
	if n.Load() != 4 {
		t.Error(n.Load())
	}
	n.Store(0)
	mode.Store("cut")
	s.has(s.do(1, "run", "three.yaml"), "unsure: “two”", "-ask-again")
	s.do(1, "run", "-continue", "three.yaml")
	if n.Load() != 2 {
		t.Error("asked again without being told", n.Load())
	}
	// the last line of the journal is torn, as after a loss of power
	j := ".callsheet/three-2.jsonl"
	b, _ := os.ReadFile(j)
	s.file(j, string(b)+`{"id":99,"ta`)
	s.do(0, "run", "-continue", "-ask-again", "three.yaml")
	if n.Load() != 4 {
		t.Error(n.Load())
	}
	b, _ = os.ReadFile(j)
	if strings.Contains(string(b), "key-that") || !strings.HasSuffix(string(b), "\n") {
		t.Error("journal")
	}
	if i, _ := os.Stat(j); i.Mode().Perm() != 0o600 {
		t.Error(i.Mode())
	}
	s.file("named.yaml", strings.Replace(three, "goal: g", "goal: g, model: big", 1))
	s.has(s.do(1, "run", "named.yaml"), "is a connection of a server")
}

func TestPushNeedsASafeWay(t *testing.T) {
	s := newShell(t)
	s.has(s.do(1, "push", "harbour-digest.yaml"), "set CALLSHEET_URL")
	s.env = map[string]string{"CALLSHEET_URL": "http://example.org", "CALLSHEET_KEY": "k"}
	s.has(s.do(1, "push", "harbour-digest.yaml"), "has to begin with https://")
}
