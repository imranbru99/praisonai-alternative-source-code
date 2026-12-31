package crew

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/imranbru99/praisonai-alternative-source-code/internal/sheet"
)

// Planned is one task of a plan.
type Planned struct {
	Task     string   `json:"task"`
	Line     int      `json:"line"`
	What     string   `json:"what"`
	After    []string `json:"after,omitempty"`
	When     string   `json:"when,omitempty"`
	Each     string   `json:"each,omitempty"`
	Model    string   `json:"model,omitempty"`
	Requests int64    `json:"requests_most"`
	Cost     int64    `json:"cost_most"` // millionths of a dollar
	Tools    []string `json:"tools,omitempty"`
	Papers   []string `json:"papers,omitempty"`
	Hosts    []string `json:"hosts,omitempty"`
	Checks   []string `json:"checks,omitempty"`
	Save     string   `json:"save,omitempty"`
	System   string   `json:"system,omitempty"`
	Text     string   `json:"text,omitempty"`
	Open     []string `json:"open,omitempty"` // values that are known only during the run
	Note     string   `json:"note,omitempty"`
}

// Plan is what would happen, before anything happens.
type Plan struct {
	Stages   [][]Planned `json:"stages"`
	Requests int64       `json:"requests_most"`
	Cost     int64       `json:"cost_most"`
	Limit    int64       `json:"cost_limit"`
	Unpriced []string    `json:"without_price,omitempty"`
}

// Draw makes a plan. Nothing is sent and no paper is opened.
func Draw(s *sheet.Sheet, inputs map[string]string, date string, model func(string) (Spec, error)) Plan {
	p := Plan{Limit: s.Limits.Cost}
	stage := map[string]int{}
	var depth func(*sheet.Task) int
	depth = func(t *sheet.Task) int {
		if n, ok := stage[t.Name]; ok {
			return n
		}
		n := 0
		for _, d := range t.Deps {
			n = max(n, depth(s.Task(d))+1)
		}
		stage[t.Name] = n
		return n
	}
	for _, t := range s.Tasks {
		n := depth(t)
		for len(p.Stages) <= n {
			p.Stages = append(p.Stages, nil)
		}
		x := Planned{Task: t.Name, Line: t.Line, After: t.Deps, Save: t.Save, Checks: t.Expect.Says(), Hosts: s.HostsOf(t)}
		if t.When != nil {
			x.When = t.When.Src
		}
		units := int64(1)
		if t.Each != nil {
			units = t.Most
			x.Each = fmt.Sprintf("once for every entry of %s, %d at most", t.Each, t.Most)
			if t.Each.Scope == "inputs" {
				units = min(units, count(inputs[t.Each.Name], false))
			}
		}
		rounds := max(1, t.Rounds)
		if t.Rounds > 0 {
			x.Each = strings.TrimPrefix(x.Each+fmt.Sprintf(", up to %d rounds until %s", t.Rounds, t.Until.Src), ", ")
		}
		open := []string{}
		v := func(f sheet.Ref) (string, bool) {
			switch f.Scope {
			case "inputs":
				if w, ok := inputs[f.Name]; ok {
					return w, true
				}
			case "run":
				return date, true
			}
			if !slices.Contains(open, f.String()) {
				open = append(open, f.String())
			}
			return "⟨" + f.String() + "⟩", true
		}
		switch {
		case t.Agent != "":
			a := s.Agent(t.Agent)
			x.What, x.Model, x.Tools, x.Papers = t.Agent+" does it", s.ModelOf(a), a.Tools, a.Reads
			x.System = system(a, t)
			x.Text, _ = t.Do.Fill(material(s, v))
			x.Requests = units * rounds * t.Tries * a.Requests
			spec, err := model(x.Model)
			if err != nil {
				x.Note = err.Error()
				if !slices.Contains(p.Unpriced, x.Model) {
					p.Unpriced = append(p.Unpriced, x.Model)
				}
				break
			}
			size := int(s.Limits.PromptMax)
			if len(open) == 0 && t.Tries == 1 && len(a.Tools) == 0 && t.Rounds == 0 {
				size = min(size, len(body(spec.Name, a, []message{{Role: "system", Content: x.System}, {Role: "user", Content: x.Text}}, false)))
			}
			x.Cost = x.Requests * spec.Most(size, a.AnswerTokens)
		case t.Plain:
			x.What = "puts a text together"
			x.Text, _ = t.Do.Fill(v)
		default:
			x.What, x.Tools = "uses the tool "+t.Use, []string{t.Use}
			if g := t.With["paper"]; g != nil {
				x.Papers = []string{g.Text.String()}
			}
			for _, k := range sheet.ToolNamed(t.Use).Args {
				g := t.With[k.Name]
				if g == nil {
					continue
				}
				w := g.Text.String()
				switch {
				case g.Expr != nil:
					w = g.Expr.Src
				case len(g.List) > 0:
					w = strings.Join(g.List, ", ")
				case len(g.Text) == 0:
					w = fmt.Sprint(g.Num)
				}
				x.Text += k.Name + ": " + w + "\n"
			}
			x.Text = strings.TrimSpace(x.Text)
		}
		slices.Sort(open)
		x.Open = open
		p.Requests += x.Requests
		p.Cost += x.Cost
		p.Stages[n] = append(p.Stages[n], x)
	}
	p.Requests = min(p.Requests, s.Limits.Requests)
	return p
}

// Most is the highest amount a run of this plan can use. Without a price only the limit is known.
func (p Plan) Most() int64 {
	if len(p.Unpriced) > 0 {
		return p.Limit
	}
	return min(p.Cost, p.Limit)
}

// Capped reports whether the limit of the sheet may stop the run.
func (p Plan) Capped() bool { return p.Cost > p.Limit }

// Tested is the result of one test of a file.
type Tested struct {
	Name     string   `json:"name"`
	Line     int      `json:"line"`
	OK       bool     `json:"ok"`
	Problems []string `json:"problems,omitempty"`
	Outcome  Outcome  `json:"-"`
	Steps    []*Step  `json:"-"`
}

// StandIn makes the surroundings of a test: its own papers and pages, and its written answers in place of a model.
func StandIn(s *sheet.Sheet, t *sheet.Test) (Env, *map[string]int) {
	used := map[string]int{}
	var at string
	e := Env{
		Model: func(n string) (Spec, error) { return Spec{Name: "stand-in"}, nil },
		Paper: func(n string) (string, error) {
			if v, ok := t.Papers[n]; ok {
				return v, nil
			}
			return "", fmt.Errorf("the test has no paper “%s”", n)
		},
		Fetch: func(_ context.Context, u string, _ []string) (string, error) {
			if v, ok := t.Pages[u]; ok {
				return v, nil
			}
			return "", fmt.Errorf("the test has no page for %s", sheet.Short(u, 100))
		},
	}
	e.Step = func(task string, _, _, _ int) { at = task }
	e.Ask = func(context.Context, string, []byte) (Reply, error) {
		n := used[at]
		if n >= len(t.Answers[at]) {
			return Reply{}, &Trouble{Text: fmt.Sprintf("The test has %d answers for “%s”, and one more was needed.", n, at)}
		}
		used[at]++
		w := t.Answers[at][n]
		if rest, ok := strings.CutPrefix(strings.TrimSpace(w), "use: "); ok {
			c := call{ID: fmt.Sprintf("call_%d", n+1), Type: "function"}
			c.Function.Name, c.Function.Args, _ = strings.Cut(rest, " ")
			if !json.Valid([]byte(c.Function.Args)) {
				return Reply{}, &Trouble{Text: "After use: and the name of a tool there has to be JSON."}
			}
			return Reply{Calls: []call{c}}, nil
		}
		return Reply{Text: w}, nil
	}
	return e, &used
}

// Try runs one test of a file, one task after the other and without a model.
func Try(ctx context.Context, s *sheet.Sheet, t *sheet.Test, date string, save func(*Step) error) Tested {
	out := Tested{Name: t.Name, Line: t.Line}
	say := func(f string, a ...any) { out.Problems = append(out.Problems, fmt.Sprintf(f, a...)) }
	in, err := s.Fill(t.Inputs)
	if err != nil {
		say("%s.", err)
		return out
	}
	env, used := StandIn(s, t)
	var last int64
	env.Save = func(x *Step) error {
		if x.ID == 0 {
			last++
			x.ID = last
			out.Steps = append(out.Steps, x)
		}
		if save != nil {
			y := *x
			return save(&y)
		}
		return nil
	}
	one := *s
	one.Limits.AtOnce = 1 // the written answers have a fixed order
	r := &Run{Sheet: &one, Inputs: in, Date: date, Env: env}
	out.Outcome = r.Do(ctx)
	failed := map[string]bool{}
	for _, x := range t.Expect {
		got := r.results[x.Task]
		bad := got == nil && out.Outcome.Task == x.Task
		failed[x.Task] = bad && x.Failed != nil && *x.Failed
		name := "“" + x.Task + "”"
		if x.Failed != nil && *x.Failed != bad {
			if bad {
				say("%s failed: %s", name, out.Outcome.Error)
			} else {
				say("%s did not fail.", name)
			}
			continue
		}
		if got == nil {
			if bad && !failed[x.Task] {
				say("%s failed: %s", name, out.Outcome.Error)
			} else if !bad {
				say("%s was not reached.", name)
			}
			continue
		}
		if x.Skipped != nil && *x.Skipped != got.skip {
			say("%s was %s.", name, map[bool]string{true: "skipped", false: "not skipped"}[got.skip])
		}
		if x.Equals != nil && strings.TrimSpace(*x.Equals) != strings.TrimSpace(got.text) {
			say("The result of %s is “%s” and not “%s”.", name, sheet.Short(got.text, 100), sheet.Short(*x.Equals, 100))
		}
		low := strings.ToLower(got.text)
		for _, w := range x.Contains {
			if !strings.Contains(low, strings.ToLower(w)) {
				say("“%s” is missing in the result of %s.", sheet.Short(w, 80), name)
			}
		}
		for _, w := range x.Lacks {
			if strings.Contains(low, strings.ToLower(w)) {
				say("“%s” is in the result of %s.", sheet.Short(w, 80), name)
			}
		}
	}
	for _, x := range t.Expect {
		if x.Requests != nil && int64((*used)[x.Task]) != *x.Requests {
			say("“%s” sent %d requests, not %d.", x.Task, (*used)[x.Task], *x.Requests)
		}
	}
	if out.Outcome.Status != "done" && !failed[out.Outcome.Task] {
		if m := fmt.Sprintf("“%s” failed: %s", out.Outcome.Task, out.Outcome.Error); !slices.Contains(out.Problems, m) {
			say("%s", m)
		}
	}
	for _, k := range s.Tasks {
		if n := len(t.Answers[k.Name]); n > (*used)[k.Name] {
			say("%d of the %d written answers for “%s” were not needed.", n-(*used)[k.Name], n, k.Name)
		}
	}
	out.OK = len(out.Problems) == 0
	return out
}

// Today is the day of a run in the given zone.
func Today(t time.Time) string { return t.Format("2006-01-02") }

var errNoModel = errors.New("no model is connected")

// NoModel answers for places without any model.
func NoModel(string) (Spec, error) { return Spec{}, errNoModel }
