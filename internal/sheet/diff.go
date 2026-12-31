package sheet

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Change is one difference between two versions in plain words.
type Change struct {
	Kind string `json:"kind"` // wider, narrower or other
	Text string `json:"text"`
	Line int    `json:"line"` // in the newer version, or 0
}

type right struct {
	gain, lose string
	line       int
}

// rights lists what a sheet may do and where its material can go.
func (s *Sheet) rights() map[string]right {
	out := map[string]right{}
	if s == nil {
		return out
	}
	put := func(key, gain, lose string, line int) {
		if _, has := out[key]; !has {
			out[key] = right{gain, lose, line}
		}
	}
	for _, m := range s.Models() {
		put("model|"+m, "It asks "+modelName(m)+".", "It no longer asks "+modelName(m)+".", 0)
	}
	for _, a := range s.Agents {
		for _, t := range a.Tools {
			put("tool|"+a.Name+"|"+t, fmt.Sprintf("The agent “%s” gets the tool %s.", a.Name, t), fmt.Sprintf("The agent “%s” loses the tool %s.", a.Name, t), a.Line)
		}
	}
	// what stands in a paper, on a page or in an input travels along with the results
	carry := map[string]map[string]bool{}
	var from func(t *Task) map[string]bool
	from = func(t *Task) map[string]bool {
		if c := carry[t.Name]; c != nil {
			return c
		}
		c := map[string]bool{}
		carry[t.Name] = c
		for _, r := range t.refs() {
			if r.Scope == "inputs" {
				c["the input “"+r.Name+"”"] = true
			}
			if d := s.Task(r.Name); r.Scope == "tasks" && d != nil {
				for k := range from(d) {
					c[k] = true
				}
			}
		}
		for _, p := range s.reads(t) {
			c["the paper “"+p+"”"] = true
		}
		for _, h := range s.HostsOf(t) {
			c["pages of "+h] = true
		}
		return c
	}
	for _, t := range s.Tasks {
		for _, p := range s.reads(t) {
			put("paper|"+p, fmt.Sprintf("It opens the paper “%s”.", p), fmt.Sprintf("It no longer opens the paper “%s”.", p), t.Line)
		}
		for _, h := range s.HostsOf(t) {
			put("host|"+h, "It opens addresses at "+h+".", "It no longer opens addresses at "+h+".", t.Line)
		}
		flow := func(src, dst, name string) {
			put("flow|"+src+"|"+dst, fmt.Sprintf("What stands in %s can now reach %s.", src, name), fmt.Sprintf("What stands in %s no longer reaches %s.", src, name), t.Line)
		}
		have := from(t)
		if a := s.Agent(t.Agent); a != nil {
			m := s.ModelOf(a)
			for _, k := range slices.Sorted(mapKeys(have)) {
				flow(k, "model "+m, modelName(m))
				if slices.Contains(a.Tools, "fetch") {
					for _, h := range a.Hosts {
						if k != "pages of "+h {
							flow(k, "host "+h, "the host "+h+", inside of an address")
						}
					}
				}
			}
		} else if g := t.With["url"]; g != nil {
			for _, r := range g.Text.Refs() {
				src := map[string]bool{}
				if r.Scope == "inputs" {
					src["the input “"+r.Name+"”"] = true
				}
				n := r.Name
				if r.Scope == "item" && t.Each != nil {
					n = t.Each.Name
					if t.Each.Scope == "inputs" {
						src["the input “"+n+"”"] = true
						n = ""
					}
				}
				if d := s.Task(n); d != nil && r.Scope != "inputs" {
					for k := range from(d) {
						src[k] = true
					}
				}
				for _, k := range slices.Sorted(mapKeys(src)) {
					for _, h := range s.HostsOf(t) {
						flow(k, "host "+h, "the host "+h+", inside of an address")
					}
				}
			}
		}
	}
	return out
}

func modelName(m string) string {
	if m == "" {
		return "the default model"
	}
	return "the model “" + m + "”"
}

// refs lists everything a task refers to.
func (t *Task) refs() (out []Ref) {
	out = append(out, t.Do.Refs()...)
	for _, k := range slices.Sorted(mapKeys(t.With)) {
		out = append(out, t.With[k].Text.Refs()...)
		out = append(out, t.With[k].Expr.Refs()...)
	}
	out = append(append(out, t.When.Refs()...), t.Until.Refs()...)
	if t.Each != nil {
		out = append(out, *t.Each)
	}
	if t.Expect != nil {
		out = append(out, t.Expect.Holds.Refs()...)
		for _, x := range append(slices.Clone(t.Expect.Contains), t.Expect.Lacks...) {
			out = append(out, x.Refs()...) // a failed check is told to the model
		}
	}
	return out
}

// Compare says in plain words what the newer version changes. was may be nil.
func Compare(was, now *Sheet) []Change {
	out := []Change{}
	add := func(kind string, line int, f string, a ...any) {
		out = append(out, Change{kind, fmt.Sprintf(f, a...), line})
	}
	a, b := was.rights(), now.rights()
	keys := slices.Sorted(mapKeys(b))
	rank := map[string]int{"model": 0, "tool": 1, "paper": 2, "host": 3, "flow": 4}
	sort.SliceStable(keys, func(i, j int) bool {
		x, _, _ := strings.Cut(keys[i], "|")
		y, _, _ := strings.Cut(keys[j], "|")
		return rank[x] < rank[y]
	})
	for _, k := range keys {
		if _, had := a[k]; !had {
			add("wider", b[k].line, "%s", b[k].gain)
		}
	}
	for _, k := range slices.Sorted(mapKeys(a)) {
		if _, has := b[k]; !has {
			add("narrower", 0, "%s", a[k].lose)
		}
	}
	old := Limits{}
	if was != nil {
		old = was.Limits
	}
	asks, asked := len(now.Models()) > 0, was != nil && len(was.Models()) > 0
	amount := func(what string, x, y int64, say func(int64) string) {
		switch {
		case x == y:
		case y > x:
			if was == nil || !asked && what != "take" {
				add("wider", now.Limits.Line, "One run may %s up to %s.", what, say(y))
			} else {
				add("wider", now.Limits.Line, "One run may %s up to %s instead of %s.", what, say(y), say(x))
			}
		default:
			add("narrower", now.Limits.Line, "One run may only %s up to %s instead of %s.", what, say(y), say(x))
		}
	}
	if asks {
		if !asked {
			old.Cost, old.Requests = 0, 0
		}
		amount("cost", old.Cost, now.Limits.Cost, Dollars)
		amount("send", old.Requests, now.Limits.Requests, func(n int64) string { return fmt.Sprintf("%d requests", n) })
	}
	if was != nil {
		amount("take", old.Minutes, now.Limits.Minutes, func(n int64) string { return fmt.Sprintf("%d minutes", n) })
	}
	if was == nil {
		add("other", 1, "This is the first version, with %d %s.", len(now.Tasks), plural(len(now.Tasks), "task", "tasks"))
		return out
	}
	if was.Name != now.Name {
		add("other", 1, "The sheet is now called “%s”.", now.Name)
	}
	if was.About != now.About {
		add("other", 1, "The description changed.")
	}
	if was.Result != now.Result {
		add("other", 1, "The result of a run now comes from “%s” instead of “%s”.", now.Result, was.Result)
	}
	if old.AtOnce != now.Limits.AtOnce {
		add("other", now.Limits.Line, "Up to %d tasks run at the same time instead of %d.", now.Limits.AtOnce, old.AtOnce)
	}
	if old.PromptMax != now.Limits.PromptMax {
		add("other", now.Limits.Line, "One request can have %d bytes instead of %d.", now.Limits.PromptMax, old.PromptMax)
	}
	for _, i := range now.Inputs {
		k := slices.IndexFunc(was.Inputs, func(o *Input) bool { return o.Name == i.Name })
		if k < 0 {
			add("other", i.Line, "The form asks for “%s”.", i.Name)
		} else if o := was.Inputs[k]; o.Type != i.Type || o.Default != i.Default || o.Optional != i.Optional || o.Max != i.Max || o.Ask != i.Ask || !slices.Equal(o.Choices, i.Choices) {
			add("other", i.Line, "The input “%s” changed.", i.Name)
		}
	}
	for _, o := range was.Inputs {
		if !slices.ContainsFunc(now.Inputs, func(i *Input) bool { return i.Name == o.Name }) {
			add("other", 0, "The form no longer asks for “%s”.", o.Name)
		}
	}
	for _, g := range now.Agents {
		o := was.Agent(g.Name)
		if o == nil {
			add("other", g.Line, "The agent “%s” is new.", g.Name)
			continue
		}
		what := []string{}
		for _, x := range []struct {
			n    string
			same bool
		}{{"role", o.Role == g.Role}, {"goal", o.Goal == g.Goal}, {"rules", o.Rules == g.Rules}, {"answer length", o.AnswerTokens == g.AnswerTokens}, {"number of requests", o.Requests == g.Requests}, {"temperature", num(o.Temperature) == num(g.Temperature)}, {"model", was.ModelOf(o) == now.ModelOf(g)}} {
			if !x.same {
				what = append(what, x.n)
			}
		}
		if len(what) > 0 {
			add("other", g.Line, "The agent “%s” has a different %s.", g.Name, join(what))
		}
	}
	for _, o := range was.Agents {
		if now.Agent(o.Name) == nil {
			add("other", 0, "The agent “%s” is gone.", o.Name)
		}
	}
	for _, t := range now.Tasks {
		o := was.Task(t.Name)
		if o == nil {
			add("other", t.Line, "The task “%s” is new.", t.Name)
			continue
		}
		what := []string{}
		diff := func(n string, x, y any) {
			if fmt.Sprint(x) != fmt.Sprint(y) {
				what = append(what, n)
			}
		}
		if o.Agent != t.Agent && t.Agent != "" && o.Agent != "" {
			add("other", t.Line, "“%s” is now done by “%s” instead of “%s”.", t.Name, t.Agent, o.Agent)
		}
		diff("way of working", o.Use+fmt.Sprint(o.Agent == "", o.Plain), t.Use+fmt.Sprint(t.Agent == "", t.Plain))
		diff("text", o.Do.String(), t.Do.String())
		diff("settings", o.settings(), t.settings())
		diff("order", o.After, t.After)
		diff("condition", o.When.src(), t.When.src())
		diff("repetition", fmt.Sprint(o.each(), o.Most, o.Until.src(), o.Rounds), fmt.Sprint(t.each(), t.Most, t.Until.src(), t.Rounds))
		diff("number of tries", o.Tries, t.Tries)
		diff("file name", o.Save, t.Save)
		diff("use of earlier answers", o.Cache, t.Cache)
		if len(what) > 0 {
			add("other", t.Line, "The task “%s” has a different %s.", t.Name, join(what))
		}
		x, y := o.Expect.lines(), t.Expect.lines()
		for _, l := range y {
			if !slices.Contains(x, l) {
				add("other", t.Line, "The result of “%s” is checked: %s.", t.Name, l)
			}
		}
		for _, l := range x {
			if !slices.Contains(y, l) {
				add("other", t.Line, "The result of “%s” is no longer checked: %s.", t.Name, l)
			}
		}
	}
	for _, o := range was.Tasks {
		if now.Task(o.Name) == nil {
			add("other", 0, "The task “%s” is gone.", o.Name)
		}
	}
	if x, y := len(was.Tests), len(now.Tests); y < x {
		add("other", 0, "There are %d tests instead of %d.", y, x)
	} else if testsText(was) != testsText(now) {
		add("other", 0, "The tests changed.")
	}
	if len(out) == 0 {
		if was.Text == now.Text {
			return out
		}
		add("other", 0, "Only comments, spaces or the order of the lines changed.")
	}
	return out
}

func testsText(s *Sheet) string {
	var b strings.Builder
	for _, t := range s.Tests {
		fmt.Fprint(&b, t.Name, t.Inputs, t.Papers, t.Pages, t.Answers)
		for _, o := range t.Expect {
			fmt.Fprint(&b, o.Task, ptr(o.Skipped), ptr(o.Failed), ptr(o.Requests), ptr(o.Equals), o.Contains, o.Lacks)
		}
	}
	return b.String()
}

func ptr[T any](p *T) string {
	if p == nil {
		return "–"
	}
	return fmt.Sprint(*p)
}

func num(p *float64) float64 {
	if p == nil {
		return -1
	}
	return *p
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func join(s []string) string {
	if len(s) < 2 {
		return strings.Join(s, "")
	}
	return strings.Join(s[:len(s)-1], ", ") + " and " + s[len(s)-1]
}

// String writes a template back.
func (t Template) String() string {
	var b strings.Builder
	for _, p := range t {
		if p.Ref != nil {
			b.WriteString("{{ " + p.Ref.String() + " }}")
		} else {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

func (e *Expr) src() string {
	if e == nil {
		return ""
	}
	return strings.Join(strings.Fields(e.Src), " ")
}

func (t *Task) each() string {
	if t.Each == nil {
		return ""
	}
	return t.Each.String()
}

func (t *Task) settings() string {
	var b strings.Builder
	for _, k := range slices.Sorted(mapKeys(t.With)) {
		g := t.With[k]
		fmt.Fprintf(&b, "%s=%s|%v|%s|%d;", k, g.Text, g.List, g.Expr.src(), g.Num)
	}
	return b.String()
}

// lines says what is checked, one sentence for each point.
func (e *Expect) lines() []string {
	out := []string{}
	if e == nil {
		return out
	}
	if e.As != "text" {
		out = append(out, "it has the form "+e.As)
	}
	for _, f := range e.Fields {
		out = append(out, fmt.Sprintf("“%s” is there as %s", f.Name, f.Type))
	}
	for _, x := range []struct {
		n int64
		s string
	}{{e.MinWords, "at least %d words"}, {e.MaxWords, "at most %d words"}, {e.MinLines, "at least %d lines"}, {e.MaxLines, "at most %d lines"}} {
		if x.n > 0 {
			out = append(out, fmt.Sprintf(x.s, x.n))
		}
	}
	for _, c := range e.Contains {
		out = append(out, "it contains “"+Short(c.String(), 60)+"”")
	}
	for _, c := range e.Lacks {
		out = append(out, "it does not contain “"+Short(c.String(), 60)+"”")
	}
	if len(e.NumbersFrom) > 0 {
		out = append(out, "every number comes from "+join(e.NumbersFrom))
	}
	if e.Holds != nil {
		out = append(out, "it is true that "+e.Holds.src())
	}
	return out
}

// Says is lines for the pages.
func (e *Expect) Says() []string { return e.lines() }

// Widens reports whether a list of changes needs an approval.
func Widens(cs []Change) bool {
	return slices.ContainsFunc(cs, func(c Change) bool { return c.Kind == "wider" })
}

// Line is one line of a comparison of two texts.
type Line struct {
	Kind     string // same, old, new or gap
	Text     string
	Old, New int
}

// Lines compares two texts line by line and keeps three lines around each change.
func Lines(was, now string) []Line {
	a, b := split(was), split(now)
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	x, y := a[head:len(a)-tail], b[head:len(b)-tail]
	all := []Line{}
	for i := range head {
		all = append(all, Line{"same", a[i], i + 1, i + 1})
	}
	if len(x)*len(y) > 9_000_000 {
		for i, l := range x {
			all = append(all, Line{"old", l, head + i + 1, 0})
		}
		for i, l := range y {
			all = append(all, Line{"new", l, 0, head + i + 1})
		}
	} else {
		// longest common part
		m := make([][]int32, len(x)+1)
		for i := range m {
			m[i] = make([]int32, len(y)+1)
		}
		for i := len(x) - 1; i >= 0; i-- {
			for j := len(y) - 1; j >= 0; j-- {
				if x[i] == y[j] {
					m[i][j] = m[i+1][j+1] + 1
				} else {
					m[i][j] = max(m[i+1][j], m[i][j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(x) || j < len(y) {
			switch {
			case i < len(x) && j < len(y) && x[i] == y[j]:
				all = append(all, Line{"same", x[i], head + i + 1, head + j + 1})
				i++
				j++
			case i < len(x) && (j == len(y) || m[i+1][j] >= m[i][j+1]):
				all = append(all, Line{"old", x[i], head + i + 1, 0})
				i++
			default:
				all = append(all, Line{"new", y[j], 0, head + j + 1})
				j++
			}
		}
	}
	for i := len(a) - tail; i < len(a); i++ {
		all = append(all, Line{"same", a[i], i + 1, i + 1 + len(b) - len(a)})
	}
	out, gap := []Line{}, false
	for i, l := range all {
		near := false
		for k := max(0, i-3); k < min(len(all), i+4); k++ {
			near = near || all[k].Kind != "same"
		}
		if near {
			out, gap = append(out, l), false
		} else if !gap {
			out, gap = append(out, Line{Kind: "gap"}), true
		}
	}
	return out
}

func split(s string) []string {
	return strings.Split(strings.TrimSuffix(strings.ReplaceAll(s, "\r\n", "\n"), "\n"), "\n")
}
