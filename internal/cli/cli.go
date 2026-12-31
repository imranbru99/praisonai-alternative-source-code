// Package cli is the command line. It works without the server.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/imranbru99/praisonai-alternative-source-code/internal/crew"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/sheet"
)

const usage = `Callsheet: a team of agents in one readable file.

  callsheet check [-json] FILE...           finds mistakes, with line and column
  callsheet format [-check] FILE...         brings files into their one form
  callsheet plan [-json] [-input k=v] FILE  shows order, texts and highest cost
  callsheet run [-input k=v] [-out DIR] FILE
  callsheet run -continue [-ask-again] FILE goes on with the last unfinished run
  callsheet test FILE...                    runs the tests inside the files, without a model
  callsheet diff [-strict] OLD NEW          says in plain words what changes
  callsheet import FILE [NEW]               reads a file with roles and tasks
  callsheet schema                          prints the JSON schema for editors
  callsheet push [-note TEXT] FILE          sends a version to a server
  callsheet pull [-latest] NAME [FILE]      fetches the version in force
  callsheet [-demo]                         starts the server

A model for run: LLM_BASE_URL, LLM_MODEL, LLM_API_KEY, and the price of a million
tokens in dollars as LLM_PRICE_IN and LLM_PRICE_OUT.
A server for push and pull: CALLSHEET_URL and CALLSHEET_KEY.
`

// Commands lists the words that start the command line instead of the server.
var Commands = []string{"check", "format", "plan", "run", "test", "diff", "import", "schema", "push", "pull", "help"}

type tool struct {
	out, err io.Writer
	env      func(string) string
	now      func() time.Time
}

type inputs map[string]string

func (i inputs) String() string { return "" }
func (i inputs) Set(s string) error {
	k, v, ok := strings.Cut(s, "=")
	if !ok {
		return errors.New("write name=value")
	}
	i[k] = v
	return nil
}

// Main runs a command and returns the exit code: 0 for good, 1 for a finding or a failure, 2 for wrong use.
func Main(args []string) int {
	t := &tool{os.Stdout, os.Stderr, os.Getenv, time.Now}
	return t.main(args)
}

func (t *tool) main(args []string) int {
	do := map[string]func([]string) int{"check": t.check, "format": t.format, "plan": t.plan, "run": t.run, "test": t.test, "diff": t.diff, "import": t.adopt, "push": t.push, "pull": t.pull,
		"schema": func([]string) int { _, _ = t.out.Write(sheet.Schema()); return 0 },
		"help":   func([]string) int { fmt.Fprint(t.out, usage); return 0 }}
	if len(args) == 0 || do[args[0]] == nil {
		fmt.Fprint(t.err, usage)
		return 2
	}
	return do[args[0]](args[1:])
}

// flags reads options in front of and behind the file names.
func (t *tool) flags(name string, args []string, set func(*flag.FlagSet)) ([]string, bool) {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(t.err)
	set(f)
	files := []string{}
	for {
		if f.Parse(args) != nil {
			return nil, false
		}
		if f.NArg() == 0 {
			return files, true
		}
		files, args = append(files, f.Arg(0)), f.Args()[1:]
	}
}

func (t *tool) fail(err error) int { fmt.Fprintln(t.err, "callsheet:", err); return 1 }

func read(name string) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 6<<20))
	return string(b), err
}

// load reads a file that has to be free of errors.
func (t *tool) load(name string) (*sheet.Sheet, error) {
	text, err := read(name)
	if err != nil {
		return nil, err
	}
	s, fs := sheet.Parse(text)
	if s == nil || sheet.Failed(fs) {
		t.show(t.err, name, fs)
		return nil, fmt.Errorf("%s has mistakes", name)
	}
	return s, nil
}

func (t *tool) show(w io.Writer, name string, fs []sheet.Finding) {
	for _, f := range fs {
		fmt.Fprintf(w, "%s:%s\n", name, f)
	}
}

func (t *tool) check(args []string) int {
	asJSON := false
	files, ok := t.flags("check", args, func(f *flag.FlagSet) { f.BoolVar(&asJSON, "json", false, "print the findings as JSON") })
	if !ok || len(files) == 0 {
		return 2
	}
	code, all := 0, map[string][]sheet.Finding{}
	for _, n := range files {
		text, err := read(n)
		if err != nil {
			return t.fail(err)
		}
		_, fs := sheet.Parse(text)
		if fs == nil {
			fs = []sheet.Finding{}
		}
		all[n] = fs
		if sheet.Failed(fs) {
			code = 1
		}
		if !asJSON {
			t.show(t.out, n, fs)
			if !sheet.Failed(fs) {
				fmt.Fprintf(t.out, "%s: ok\n", n)
			}
		}
	}
	if asJSON {
		t.json(all)
	}
	return code
}

func (t *tool) json(v any) {
	e := json.NewEncoder(t.out)
	e.SetIndent("", "  ")
	e.SetEscapeHTML(false)
	_ = e.Encode(v)
}

func (t *tool) format(args []string) int {
	look := false
	files, ok := t.flags("format", args, func(f *flag.FlagSet) {
		f.BoolVar(&look, "check", false, "change nothing, only name the files that would change")
	})
	if !ok || len(files) == 0 {
		return 2
	}
	code := 0
	for _, n := range files {
		text, err := read(n)
		if err != nil {
			return t.fail(err)
		}
		out, fs := sheet.Format(text)
		if out == "" {
			t.show(t.err, n, fs)
			code = 1
			continue
		}
		if out == text {
			continue
		}
		fmt.Fprintln(t.out, n)
		if look {
			code = 1
		} else if err := replace(n, []byte(out)); err != nil {
			return t.fail(err)
		}
	}
	return code
}

// replace writes a file so that it is never there by half.
func replace(name string, b []byte) error {
	mode := fs.FileMode(0o644)
	if i, err := os.Stat(name); err == nil {
		mode = i.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(name), ".callsheet-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Chmod(f.Name(), mode)
	}
	if err == nil {
		err = os.Rename(f.Name(), name)
	}
	return err
}

func (t *tool) price() (crew.Price, error) {
	p := crew.Price{}
	for k, to := range map[string]*int64{"LLM_PRICE_IN": &p.In, "LLM_PRICE_OUT": &p.Out} {
		v := t.env(k)
		if v == "" {
			return p, fmt.Errorf("the price of the model is not known. Set LLM_PRICE_IN and LLM_PRICE_OUT to dollars for a million tokens, or to 0 for a local model")
		}
		if x, ok := sheet.Number(v); !ok || x.Sign() < 0 {
			return p, fmt.Errorf("%s has to be an amount such as 0.15", k)
		}
		*to = sheet.Micros(v)
	}
	return p, nil
}

// model describes the only model the command line knows. Agents with another connection need the server.
func (t *tool) model(name string) (crew.Spec, error) {
	if name != "" {
		// LLM_MODEL_BIG and so on would hide where a text goes, so a named connection is not guessed
		return crew.Spec{}, fmt.Errorf("the model “%s” is a connection of a server. The command line knows one model: leave out model, or run this sheet on the server", name)
	}
	if t.env("LLM_BASE_URL") == "" || t.env("LLM_MODEL") == "" {
		return crew.Spec{}, errors.New("no model is connected. Set LLM_BASE_URL and LLM_MODEL")
	}
	p, err := t.price()
	return crew.Spec{Name: t.env("LLM_MODEL"), Price: p}, err
}

func (t *tool) plan(args []string) int {
	in, asJSON := inputs{}, false
	files, ok := t.flags("plan", args, func(f *flag.FlagSet) {
		f.Var(in, "input", "name=value, as often as needed")
		f.BoolVar(&asJSON, "json", false, "print the plan as JSON")
	})
	if !ok || len(files) != 1 {
		return 2
	}
	s, err := t.load(files[0])
	if err != nil {
		return t.fail(err)
	}
	v, err := s.Fill(in)
	if err != nil {
		return t.fail(err)
	}
	p := crew.Draw(s, v, crew.Today(t.now()), t.model)
	if asJSON {
		t.json(p)
		return 0
	}
	for i, st := range p.Stages {
		note := ""
		if len(st) > 1 {
			note = ", at the same time where they can"
		}
		fmt.Fprintf(t.out, "Stage %d%s\n", i+1, note)
		for _, x := range st {
			fmt.Fprintf(t.out, "  %s (line %d) %s\n", x.Task, x.Line, x.What)
			for _, l := range [][2]string{{"only when", x.When}, {"", x.Each}, {"tools", strings.Join(x.Tools, ", ")}, {"opens", strings.Join(append(slices.Clone(x.Papers), x.Hosts...), ", ")}, {"checks", strings.Join(x.Checks, "; ")}, {"saves", x.Save}} {
				if l[1] != "" {
					fmt.Fprintf(t.out, "    %s\n", strings.TrimSpace(l[0]+" "+l[1]))
				}
			}
			if x.System != "" {
				fmt.Fprintf(t.out, "    sent as rules:\n%s\n    sent as assignment:\n", indent(x.System))
			}
			fmt.Fprintln(t.out, indent(x.Text))
			if x.Note != "" {
				fmt.Fprintf(t.out, "    cost: not known, %s\n", x.Note)
			} else if x.Requests > 0 {
				fmt.Fprintf(t.out, "    at most %d %s, %s\n", x.Requests, plural(x.Requests, "request", "requests"), sheet.Dollars(x.Cost))
			}
		}
	}
	switch {
	case p.Requests == 0:
		fmt.Fprintln(t.out, "This run asks no model and costs nothing.")
	case len(p.Unpriced) > 0:
		fmt.Fprintf(t.out, "The most this run can cost is its limit of %s.\n", sheet.Dollars(p.Limit))
	case p.Capped():
		fmt.Fprintf(t.out, "The most this run can cost is its limit of %s. Without the limit it could be %s.\n", sheet.Dollars(p.Limit), sheet.Dollars(p.Cost))
	default:
		fmt.Fprintf(t.out, "The most this run can cost is %s, its limit is %s.\n", sheet.Dollars(p.Cost), sheet.Dollars(p.Limit))
	}
	return 0
}

func plural(n int64, a, b string) string {
	if n == 1 {
		return a
	}
	return b
}

func indent(s string) string {
	return "      " + strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n      ")
}

func (t *tool) test(args []string) int {
	files, ok := t.flags("test", args, func(*flag.FlagSet) {})
	if !ok || len(files) == 0 {
		return 2
	}
	code := 0
	for _, n := range files {
		s, err := t.load(n)
		if err != nil {
			return t.fail(err)
		}
		if len(s.Tests) == 0 {
			fmt.Fprintf(t.out, "%s: no tests\n", n)
		}
		for _, x := range s.Tests {
			r := crew.Try(context.Background(), s, x, crew.Today(t.now()), nil)
			if r.OK {
				fmt.Fprintf(t.out, "ok    %s: %s\n", n, x.Name)
				continue
			}
			code = 1
			fmt.Fprintf(t.out, "WRONG %s:%d %s\n", n, x.Line, x.Name)
			for _, p := range r.Problems {
				fmt.Fprintln(t.out, "      "+p)
			}
		}
	}
	return code
}

func (t *tool) diff(args []string) int {
	strict := false
	files, ok := t.flags("diff", args, func(f *flag.FlagSet) {
		f.BoolVar(&strict, "strict", false, "end with code 1 when the new version may do or spend more")
	})
	if !ok || len(files) != 2 {
		return 2
	}
	was, err := t.load(files[0])
	if err != nil {
		return t.fail(err)
	}
	now, err := t.load(files[1])
	if err != nil {
		return t.fail(err)
	}
	cs := sheet.Compare(was, now)
	if len(cs) == 0 {
		fmt.Fprintln(t.out, "Nothing changes.")
	}
	for _, c := range cs {
		sign := map[string]string{"wider": "+ MORE ", "narrower": "- less ", "other": "  "}[c.Kind]
		at := ""
		if c.Line > 0 {
			at = fmt.Sprintf(" (line %d)", c.Line)
		}
		fmt.Fprintln(t.out, sign+c.Text+at)
	}
	if strict && sheet.Widens(cs) {
		return 1
	}
	return 0
}

func (t *tool) adopt(args []string) int {
	files, ok := t.flags("import", args, func(*flag.FlagSet) {})
	if !ok || len(files) < 1 || len(files) > 2 {
		return 2
	}
	text, err := read(files[0])
	if err != nil {
		return t.fail(err)
	}
	out, notes, err := sheet.Adopt(text)
	for _, n := range notes {
		what := "left out"
		if n.Taken {
			what = "changed"
		}
		fmt.Fprintf(t.err, "%s:%d %s: %s\n", files[0], n.Line, what, n.Text)
	}
	if err != nil {
		return t.fail(err)
	}
	if len(files) == 1 {
		fmt.Fprint(t.out, out)
		return 0
	}
	if err := fresh(files[1], []byte(out)); err != nil {
		return t.fail(err)
	}
	return 0
}

// fresh writes a file that must not be there yet.
func fresh(name string, b []byte) error {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Close())
}

// begun is the first line of a journal: everything the run needs, as it was when it began.
type begun struct {
	Text   string            `json:"text"`
	Inputs map[string]string `json:"inputs"`
	Date   string            `json:"date"`
	Papers map[string]string `json:"papers"`
	File   string            `json:"file"`
}

type journal struct {
	name  string
	f     *os.File
	first begun
	steps []*crew.Step
	ended bool
}

func openJournal(name string) (*journal, error) {
	j := &journal{name: name}
	b, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	at := map[int64]int{}
	good := 0
	for i, l := range bytes.SplitAfter(b, []byte("\n")) {
		if len(l) == 0 {
			break
		}
		if l[len(l)-1] != '\n' {
			break // the program ended while it wrote this line
		}
		if i == 0 {
			if json.Unmarshal(l, &j.first) != nil {
				return nil, fmt.Errorf("%s cannot be read", name)
			}
			good += len(l)
			continue
		}
		var s crew.Step
		if json.Unmarshal(l, &s) != nil {
			return nil, fmt.Errorf("%s cannot be read", name)
		}
		good += len(l)
		if s.Kind == "end" {
			j.ended = true
			continue
		}
		if k, ok := at[s.ID]; ok {
			j.steps[k] = &s
		} else {
			at[s.ID] = len(j.steps)
			j.steps = append(j.steps, &s)
		}
	}
	if good == 0 {
		return nil, fmt.Errorf("%s is empty", name)
	}
	if j.f, err = os.OpenFile(name, os.O_WRONLY, 0o600); err != nil {
		return nil, err
	}
	if err = j.f.Truncate(int64(good)); err == nil {
		_, err = j.f.Seek(int64(good), io.SeekStart)
	}
	return j, err
}

func (j *journal) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err = j.f.Write(append(b, '\n')); err != nil {
		return err
	}
	return j.f.Sync() // a request is only sent when this line is safe
}

func (t *tool) run(args []string) int {
	in, on, again, out := inputs{}, false, false, "out"
	files, ok := t.flags("run", args, func(f *flag.FlagSet) {
		f.Var(in, "input", "name=value, as often as needed")
		f.BoolVar(&on, "continue", false, "go on with the last unfinished run of this file")
		f.BoolVar(&again, "ask-again", false, "with -continue: send a request again whose outcome is not known")
		f.StringVar(&out, "out", out, "folder for the files a run saves")
	})
	if !ok || len(files) != 1 {
		return 2
	}
	file := files[0]
	dir := filepath.Dir(file)
	home := filepath.Join(dir, ".callsheet")
	stem := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	old, _ := filepath.Glob(filepath.Join(home, "*.jsonl"))
	old = slices.DeleteFunc(old, func(n string) bool {
		b, rest := strings.TrimSuffix(filepath.Base(n), ".jsonl"), ""
		b, rest = b[:max(0, strings.LastIndexByte(b, '-'))], b[strings.LastIndexByte(b, '-')+1:]
		_, err := strconv.Atoi(rest)
		return b != stem || err != nil
	})
	slices.SortFunc(old, func(a, b string) int {
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	})
	var j *journal
	if on {
		if len(in) > 0 {
			return t.fail(errors.New("a run that goes on keeps its inputs, so -input has no place here"))
		}
		for i := len(old) - 1; i >= 0 && j == nil; i-- {
			k, err := openJournal(old[i])
			if err != nil {
				return t.fail(err)
			}
			if k.ended {
				_ = k.f.Close()
				continue
			}
			j = k
		}
		if j == nil {
			return t.fail(fmt.Errorf("there is no unfinished run of %s", file))
		}
		if now, err := read(file); err == nil && now != j.first.Text {
			fmt.Fprintf(t.err, "%s has changed since. This run keeps the version it began with.\n", file)
		}
		for _, s := range j.steps {
			if s.Kind == "request" && (s.Status == "unsure" || s.Status == "asked") && again {
				s.Status = "lost"
				s.Why = append(s.Why, "Asked again on demand. The first request may have been paid as well.")
				if err := j.write(s); err != nil {
					return t.fail(err)
				}
			}
		}
	} else {
		s, err := t.load(file)
		if err != nil {
			return t.fail(err)
		}
		v, err := s.Fill(in)
		if err != nil {
			return t.fail(err)
		}
		for _, m := range s.Models() {
			if _, err := t.model(m); err != nil {
				return t.fail(err)
			}
		}
		first := begun{Text: s.Text, Inputs: v, Date: crew.Today(t.now()), Papers: map[string]string{}, File: filepath.Base(file)}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return t.fail(err)
		}
		defer root.Close()
		for _, n := range s.Papers() {
			if first.Papers[n], err = paper(root, n); err != nil {
				return t.fail(err)
			}
		}
		if err := os.MkdirAll(home, 0o700); err != nil {
			return t.fail(err)
		}
		n := 1
		if len(old) > 0 {
			b := strings.TrimSuffix(filepath.Base(old[len(old)-1]), ".jsonl")
			k, _ := strconv.Atoi(b[strings.LastIndexByte(b, '-')+1:])
			n = k + 1
		}
		name := filepath.Join(home, fmt.Sprintf("%s-%d.jsonl", stem, n))
		if err := fresh(name, nil); err != nil {
			return t.fail(err)
		}
		_ = os.Chmod(name, 0o600)
		f, err := os.OpenFile(name, os.O_WRONLY, 0o600)
		if err != nil {
			return t.fail(err)
		}
		j = &journal{name: name, f: f, first: first}
		if err := j.write(first); err != nil {
			return t.fail(err)
		}
	}
	defer j.f.Close()
	s, fs := sheet.Parse(j.first.Text)
	if s == nil || sheet.Failed(fs) {
		return t.fail(errors.New("the file of this run is not accepted by this version of the program"))
	}
	private := t.env("ALLOW_PRIVATE_NETWORK") == "true"
	var last int64
	for _, x := range j.steps {
		last = max(last, x.ID)
	}
	ctx, end := context.WithCancel(context.Background())
	defer end()
	var stop atomic.Bool
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt)
	defer signal.Stop(sig)
	go func() {
		select {
		case <-sig:
		case <-ctx.Done():
			return
		}
		stop.Store(true)
		fmt.Fprintln(t.err, "Stopping after the requests that are out. Press once more to leave them.")
		select {
		case <-sig:
			end()
		case <-ctx.Done():
		}
	}()
	store := filepath.Join(home, "answers")
	r := &crew.Run{Sheet: s, Inputs: j.first.Inputs, Date: j.first.Date, Past: j.steps, Env: crew.Env{
		Model: t.model,
		Ask: func(c context.Context, _ string, b []byte) (crew.Reply, error) {
			return crew.Service{Base: t.env("LLM_BASE_URL"), Key: t.env("LLM_API_KEY"), Private: true}.Ask(c, b)
		},
		Paper: func(n string) (string, error) {
			if p, ok := j.first.Papers[n]; ok {
				return p, nil
			}
			return "", fmt.Errorf("there is no paper “%s”", n)
		},
		Fetch: crew.Fetcher(private),
		Save: func(x *crew.Step) error {
			if x.ID == 0 {
				last++
				x.ID = last
			}
			t.say(x)
			return j.write(x)
		},
		Kept: func(h string) (crew.Reply, bool) {
			var p crew.Reply
			b, err := os.ReadFile(filepath.Join(store, h+".json"))
			return p, err == nil && json.Unmarshal(b, &p) == nil
		},
		Keep: func(h string, p crew.Reply) {
			if os.MkdirAll(store, 0o700) == nil {
				b, _ := json.Marshal(p)
				_ = replace(filepath.Join(store, h+".json"), b)
				_ = os.Chmod(filepath.Join(store, h+".json"), 0o600)
			}
		},
		Stop: stop.Load, Pause: 2 * time.Second,
	}}
	o := r.Do(ctx)
	if o.Status == "done" {
		if err := j.write(crew.Step{Kind: "end", Status: o.Status}); err != nil {
			return t.fail(err)
		}
	}
	for _, n := range slices.Sorted(keysOf(o.Files)) {
		if err := os.MkdirAll(out, 0o755); err != nil {
			return t.fail(err)
		}
		root, err := os.OpenRoot(out)
		if err != nil {
			return t.fail(err)
		}
		err = root.WriteFile(n, []byte(o.Files[n]), 0o644)
		_ = root.Close()
		if err != nil {
			return t.fail(err)
		}
		fmt.Fprintf(t.err, "saved %s\n", filepath.Join(out, n))
	}
	if o.Asked > 0 {
		fmt.Fprintf(t.err, "%d %s, %s\n", o.Asked, plural(o.Asked, "request", "requests"), sheet.Dollars(o.Cost))
	}
	if o.Status != "done" {
		at := ""
		if o.Task != "" {
			at = fmt.Sprintf("“%s” (line %d): ", o.Task, o.Line)
		}
		fmt.Fprintf(t.err, "%s: %s%s\n", o.Status, at, o.Error)
		if o.Status == "unsure" {
			fmt.Fprintf(t.err, "To send this request again, although it may already have been paid:\n  callsheet run -continue -ask-again %s\n", file)
		} else {
			fmt.Fprintf(t.err, "What is finished is kept. To go on:\n  callsheet run -continue %s\n", file)
		}
		return 1
	}
	fmt.Fprintln(t.out, strings.TrimSpace(o.Result))
	return 0
}

func keysOf(m map[string]string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// say tells on the screen how far a run is.
func (t *tool) say(x *crew.Step) {
	name := x.Task
	if x.Item > 0 {
		name += fmt.Sprintf(" [%d]", x.Item)
	}
	switch {
	case x.Kind == "task" && x.Status != "old":
		fmt.Fprintf(t.err, "%-9s%s\n", x.Status, name)
	case x.Kind == "request" && x.Status == "asked":
		fmt.Fprintf(t.err, "%-9s%s\n", "asks", name)
	case x.Kind == "check" && x.Status == "failed":
		fmt.Fprintf(t.err, "%-9s%s: %s\n", "check", name, strings.Join(x.Why, " "))
	}
}

// paper reads a file beside the sheet. Links that lead out of the folder are not followed.
func paper(root *os.Root, name string) (string, error) {
	f, err := root.Open(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("the paper “%s” is not beside the sheet", name)
		}
		return "", fmt.Errorf("the paper “%s” cannot be opened", name)
	}
	defer f.Close()
	if i, err := f.Stat(); err != nil || !i.Mode().IsRegular() {
		return "", fmt.Errorf("the paper “%s” is not a file", name)
	}
	b, err := io.ReadAll(io.LimitReader(f, 2<<20+1))
	if err != nil {
		return "", err
	}
	if len(b) > 2<<20 {
		return "", fmt.Errorf("the paper “%s” is larger than 2 MB", name)
	}
	if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return "", fmt.Errorf("the paper “%s” is not UTF-8 text", name)
	}
	return string(b), nil
}

// held remembers which version of a server a file came from.
type held struct {
	ID      int64  `json:"id"`
	Version int64  `json:"version"`
	Hash    string `json:"hash"`
}

func (t *tool) call(method, path string, in, out any) (int, error) {
	base, key := strings.TrimRight(t.env("CALLSHEET_URL"), "/"), t.env("CALLSHEET_KEY")
	u, err := url.Parse(base)
	if base == "" || key == "" || err != nil {
		return 0, errors.New("set CALLSHEET_URL and CALLSHEET_KEY")
	}
	if h := u.Hostname(); u.Scheme != "https" && !(u.Scheme == "http" && (h == "localhost" || h == "127.0.0.1" || h == "::1")) {
		return 0, errors.New("CALLSHEET_URL has to begin with https://, otherwise the key can be read on the way")
	}
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	q, err := http.NewRequest(method, base+"/api/v1"+path, body)
	if err != nil {
		return 0, err
	}
	q.Header.Set("Authorization", "Bearer "+key)
	q.Header.Set("Content-Type", "application/json")
	c := http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(q)
	if err != nil {
		return 0, errors.New("the server could not be reached")
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return 0, err
	}
	var e struct {
		Error string `json:"error"`
	}
	if res.StatusCode >= 300 {
		if json.Unmarshal(b, &e) != nil || e.Error == "" {
			e.Error = fmt.Sprintf("the server answered with status %d", res.StatusCode)
		}
		return res.StatusCode, errors.New(e.Error)
	}
	return res.StatusCode, json.Unmarshal(b, out)
}

func (t *tool) links(file string) (string, map[string]held) {
	name := filepath.Join(filepath.Dir(file), ".callsheet", "server.json")
	m := map[string]held{}
	if b, err := os.ReadFile(name); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return name, m
}

func (t *tool) keep(file string, h held) error {
	name, m := t.links(file)
	m[strings.TrimRight(t.env("CALLSHEET_URL"), "/")+" "+filepath.Base(file)] = h
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	return replace(name, append(b, '\n'))
}

type pushed struct {
	ID      int64          `json:"id"`
	Name    string         `json:"name"`
	Version int64          `json:"version"`
	Status  string         `json:"status"`
	Text    string         `json:"text"`
	Changes []sheet.Change `json:"changes"`
}

func (t *tool) push(args []string) int {
	note := ""
	files, ok := t.flags("push", args, func(f *flag.FlagSet) { f.StringVar(&note, "note", "", "a sentence about this version") })
	if !ok || len(files) != 1 {
		return 2
	}
	s, err := t.load(files[0])
	if err != nil {
		return t.fail(err)
	}
	_, m := t.links(files[0])
	h := m[strings.TrimRight(t.env("CALLSHEET_URL"), "/")+" "+filepath.Base(files[0])]
	var out pushed
	path, in := "/sheets", map[string]any{"text": s.Text, "note": note}
	if h.ID > 0 {
		path, in["base"] = fmt.Sprintf("/sheets/%d/versions", h.ID), h.Version
	}
	code, err := t.call("POST", path, in, &out)
	if code == 409 {
		return t.fail(fmt.Errorf("%w. Fetch it with callsheet pull into another file and compare them with callsheet diff", err))
	}
	if err != nil {
		return t.fail(err)
	}
	if err := t.keep(files[0], held{out.ID, out.Version, sum(s.Text)}); err != nil {
		return t.fail(err)
	}
	for _, c := range out.Changes {
		if c.Kind == "wider" {
			fmt.Fprintln(t.out, "+ MORE "+c.Text)
		}
	}
	fmt.Fprintf(t.out, "Version %d of “%s” is %s.\n", out.Version, out.Name, out.Status)
	return 0
}

func (t *tool) pull(args []string) int {
	force, latest := false, false
	files, ok := t.flags("pull", args, func(f *flag.FlagSet) {
		f.BoolVar(&force, "force", false, "overwrite a file with changes that were not pushed")
		f.BoolVar(&latest, "latest", false, "fetch the newest version, also when it still waits for an approval")
	})
	if !ok || len(files) < 1 || len(files) > 2 {
		return 2
	}
	var out pushed
	path := "/sheets/named?name=" + url.QueryEscape(files[0])
	if latest {
		path += "&latest=1"
	}
	if _, err := t.call("GET", path, nil, &out); err != nil {
		return t.fail(err)
	}
	file := sheet.FileName(out.Name)
	if len(files) == 2 {
		file = files[1]
	}
	if now, err := read(file); err == nil && !force {
		_, m := t.links(file)
		if h := m[strings.TrimRight(t.env("CALLSHEET_URL"), "/")+" "+filepath.Base(file)]; now != out.Text && h.Hash != sum(now) {
			return t.fail(fmt.Errorf("%s has changes that were not pushed. Name another file, or add -force to lose them", file))
		}
	}
	if err := replace(file, []byte(out.Text)); err != nil {
		return t.fail(err)
	}
	if err := t.keep(file, held{out.ID, out.Version, sum(out.Text)}); err != nil {
		return t.fail(err)
	}
	fmt.Fprintf(t.out, "%s holds version %d of “%s”.\n", file, out.Version, out.Name)
	return 0
}

func sum(s string) string { return crew.Sum(s) }
