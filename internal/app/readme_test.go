package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/imranbru99/praisonai-alternative-source-code/internal/cli"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/sheet"
)

// The commands and the sheet in the README have to work as they stand there.
func TestReadme(t *testing.T) {
	b, err := os.ReadFile("../../README.md")
	must(t, err)
	text := string(b)
	y := regexp.MustCompile("(?s)```yaml\n(.*?)```").FindStringSubmatch(text)
	if s, fs := sheet.Parse(y[1]); sheet.Failed(fs) || len(s.Tasks) != 2 {
		t.Fatal(fs)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "callsheet")
	if out, err := exec.Command("go", "build", "-o", bin, "../..").CombinedOutput(); err != nil {
		t.Skip("cannot build here: ", string(out))
	}
	must(t, os.CopyFS(filepath.Join(dir, "examples"), os.DirFS("../../examples")))
	n := 0
	for _, l := range strings.Split(text, "\n") {
		if !strings.HasPrefix(l, "./callsheet ") {
			continue
		}
		n++
		c := exec.Command("sh", "-c", l)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", l, err, out)
		}
	}
	if n < 4 {
		t.Error("only", n, "commands found")
	}
	// the page with the documentation names only commands that exist
	d, err := os.ReadFile("../../web/templates/_app.html")
	must(t, err)
	for _, m := range regexp.MustCompile(`(?m)^(?:<p>.*<pre>)?callsheet (\w+)`).FindAllStringSubmatch(string(d), -1) {
		if !slices.Contains(cli.Commands, m[1]) {
			t.Error("no such command:", m[1])
		}
	}
}

// What the pages say about rights is what the program compares.
func TestWhatWaitsForAnApproval(t *testing.T) {
	base := "sheet: R\ninputs:\n  x: {type: text}\nlimits: {cost: 0.40, requests: 5}\nagents:\n  a:\n    role: r\n    goal: g\n    answer_tokens: 200\ntasks:\n  t:\n    agent: a\n    do: Write\n    expect: {max_words: 50}\n"
	was, fs := sheet.Parse(base)
	if sheet.Failed(fs) {
		t.Fatal(fs)
	}
	for _, c := range []struct {
		old, new string
		wide     bool
	}{
		{"cost: 0.40", "cost: 0.41", true},
		{"cost: 0.40", "cost: 0.39", false},
		{"requests: 5", "requests: 6", true},
		{"    answer_tokens: 200\n", "    answer_tokens: 200\n    tools: [read_text]\n    reads: [p.md]\n", true},
		{"    answer_tokens: 200\n", "    answer_tokens: 200\n    tools: [fetch]\n    hosts: [example.org]\n", true},
		{"do: Write", "do: Write well", false},
		{"do: Write", "do: Write", false},
	} {
		now, fs := sheet.Parse(strings.Replace(base, c.old, c.new, 1))
		if sheet.Failed(fs) {
			t.Fatal(c.new, fs)
		}
		if got := sheet.Widens(sheet.Compare(was, now)); got != c.wide {
			t.Errorf("%q: %v", c.new, got)
		}
	}
}
