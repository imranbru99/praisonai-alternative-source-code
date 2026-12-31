package sheet

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/imranbru99/praisonai-alternative-source-code/internal/yam"
)

// Note says what happened to a line of a file from another program.
type Note struct {
	Line  int    `json:"line"`
	Taken bool   `json:"taken"`
	Text  string `json:"text"`
}

var (
	braces   = regexp.MustCompile(`\{\s*([\pL_][\pL\pN_]*)\s*\}`)
	twoBrace = regexp.MustCompile(`\{\{[^{}]*\}\}`)
)

// Adopt reads a file with roles and tasks in the common form of agent frameworks and writes a sheet.
// Everything that is not taken over is named with its line.
func Adopt(text string) (string, []Note, error) {
	d, err := yam.Parse(text)
	if err != nil {
		return "", nil, fmt.Errorf("%w This part of YAML is not read here", err)
	}
	a := &adopter{taken: map[string]string{}, inputs: map[string]bool{}}
	root := d.Root
	people := root.Get("roles")
	if people == nil || people.Kind != yam.Map {
		people = root.Get("agents")
	}
	if people == nil || people.Kind != yam.Map || len(people.Pairs) == 0 {
		return "", nil, fmt.Errorf("the file has neither roles nor agents with names. Files with the groups roles and tasks can be read")
	}
	name := "Adopted team"
	about := ""
	for _, p := range root.Pairs {
		switch p.Key {
		case "roles", "agents", "tasks", "steps":
		case "topic", "input":
			a.topic = one(p.Value)
			a.note(p.Line, true, fmt.Sprintf("“%s” became the default of the input topic.", p.Key))
		case "name", "title":
			name = Short(one(p.Value), 90)
			a.note(p.Line, true, "The name was taken over.")
		case "description":
			about = one(p.Value)
			a.note(p.Line, true, "The description was taken over.")
		case "framework":
			a.note(p.Line, false, fmt.Sprintf("framework: %s has no meaning here. There is one way of running, described in the documentation.", Short(one(p.Value), 40)))
		default:
			a.note(p.Line, false, fmt.Sprintf("“%s” was not taken over.", Short(p.Key, 40)))
		}
	}
	type person struct {
		name, role, goal, rules string
		tools                   []string
	}
	who, keys, work := []person{}, map[string]string{}, []job{}
	for _, p := range people.Pairs {
		n := a.name(p.Key, "agent")
		keys[p.Key] = n
		g := person{name: n}
		for _, q := range p.Value.Pairs {
			switch q.Key {
			case "role", "name":
				if g.role == "" || q.Key == "role" {
					g.role = strings.TrimSpace(a.words(q, false))
				}
			case "goal":
				g.goal = strings.TrimSpace(a.words(q, false))
			case "backstory", "instructions":
				g.rules = strings.TrimSpace(g.rules + "\n" + a.words(q, false))
				if q.Key == "backstory" {
					a.note(q.Line, true, "The backstory became rules.")
				}
			case "tools":
				for _, i := range q.Value.Items {
					t := one(i.Value)
					if t == "" {
						continue
					}
					a.note(i.Value.Line, false, fmt.Sprintf("The tool “%s” is not known. This program has: %s.", Short(t, 40), strings.Join(ToolNames(), ", ")))
				}
				if q.Value.Kind == yam.Text {
					a.note(q.Line, false, fmt.Sprintf("The tool “%s” is not known.", Short(one(q.Value), 40)))
				}
			case "tasks":
				if q.Value.Kind == yam.Map {
					for _, x := range q.Value.Pairs {
						work = append(work, job{key: x.Key, line: x.Line, by: p.Key, n: x.Value})
					}
				} else {
					for i, x := range q.Value.Items {
						work = append(work, job{key: fmt.Sprintf("%s_%d", p.Key, i+1), line: x.Value.Line, by: p.Key, n: x.Value})
					}
				}
			default:
				a.note(q.Line, false, fmt.Sprintf("“%s” of the agent %s was not taken over.", Short(q.Key, 40), n))
			}
		}
		if g.role == "" {
			g.role = strings.ReplaceAll(p.Key, "_", " ")
		}
		if g.goal == "" {
			g.goal = "Do the task well."
			a.note(p.Line, true, fmt.Sprintf("The agent %s had no goal. A general one was written.", n))
		}
		who = append(who, g)
	}
	for _, k := range []string{"tasks", "steps"} {
		t := root.Get(k)
		if t == nil {
			continue
		}
		for _, p := range t.Pairs {
			work = append(work, job{key: p.Key, line: p.Line, by: one(p.Value.Get("agent")), n: p.Value})
		}
		for i, it := range t.Items {
			key := one(it.Value.Get("name"))
			if key == "" {
				key = fmt.Sprintf("step_%d", i+1)
			}
			work = append(work, job{key: key, line: it.Value.Line, by: one(it.Value.Get("agent")), n: it.Value})
		}
	}
	if len(work) == 0 {
		for _, g := range who {
			work = append(work, job{key: g.name + "_task", by: "", line: 0, n: &yam.Node{Kind: yam.Map}, whole: g.name})
		}
		a.note(1, true, "The file has no tasks. Each agent got one with the topic.")
		a.inputs["topic"] = true
	}
	tkeys := map[string]string{}
	for i := range work {
		work[i].name = a.name(work[i].key, "task")
		tkeys[work[i].key] = work[i].name
	}
	var b strings.Builder
	q := func(s string) string { return yam.Scalar(&yam.Node{Kind: yam.Text, Val: s}, false) }
	block := func(pad, key, s string) {
		s = strings.TrimSpace(s)
		if strings.Contains(s, "\n") {
			b.WriteString(pad + key + ": |-\n")
			for _, l := range strings.Split(s, "\n") {
				b.WriteString(pad + "  " + strings.TrimRight(l, " \t") + "\n")
			}
			return
		}
		b.WriteString(pad + key + ": " + q(s) + "\n")
	}
	b.WriteString("limits:\n  cost: 0.50\n\nagents:\n")
	for _, g := range who {
		b.WriteString("  " + g.name + ":\n")
		block("    ", "role", g.role)
		block("    ", "goal", g.goal)
		if g.rules != "" {
			block("    ", "rules", g.rules)
		}
	}
	a.note(1, true, "A limit of $0.50 for a run was added. Change it to what you want to spend.")
	b.WriteString("\ntasks:\n")
	before := ""
	for _, j := range work {
		agent := keys[j.by]
		if j.whole != "" {
			agent = j.whole
		}
		if agent == "" {
			agent = who[0].name
			a.note(j.line, false, fmt.Sprintf("“%s” does not name a known agent. It was given to %s.", j.key, agent))
		}
		do, use, async := "", []string{}, false
		if j.n.Kind == yam.Text {
			do = a.words(&yam.Pair{Key: "task", Line: j.line, Value: j.n}, true)
		}
		for _, p := range j.n.Pairs {
			switch p.Key {
			case "description", "action", "task", "prompt":
				do = strings.TrimSpace(a.words(p, true) + "\n" + do)
			case "expected_output":
				do = strings.TrimSpace(do + "\nWhat is expected: " + a.words(p, true))
				a.note(p.Line, true, "The expected output became a sentence of the assignment. Rules under expect can check it.")
			case "agent", "name":
			case "context", "dependencies", "depends_on":
				for _, i := range p.Value.Items {
					if n := tkeys[one(i.Value)]; n != "" && n != j.name {
						use = append(use, n)
					} else {
						a.note(i.Value.Line, false, fmt.Sprintf("There is no task “%s” to take a result from.", Short(one(i.Value), 40)))
					}
				}
			case "async_execution":
				async = one(p.Value) == "true"
				a.note(p.Line, true, "Tasks that do not need each other run at the same time without being told.")
			default:
				a.note(p.Line, false, fmt.Sprintf("“%s” of the task %s was not taken over.", Short(p.Key, 40), j.name))
			}
		}
		if do == "" {
			do = "Work on this topic: {{ inputs.topic }}"
			a.inputs["topic"] = true
			if j.line > 0 {
				a.note(j.line, true, fmt.Sprintf("The task %s had no description. A general one was written.", j.name))
			}
		}
		if len(use) == 0 && before != "" && !async {
			use = append(use, before)
		}
		for _, u := range use {
			do += "\n\nResult of " + u + ":\n{{ tasks." + u + ".result }}"
		}
		b.WriteString("  " + j.name + ":\n    agent: " + agent + "\n")
		block("    ", "do", do)
		before = j.name
	}
	rest := b.String()
	b = strings.Builder{}
	fmt.Fprintf(&b, "sheet: %s\n", q(name))
	if strings.TrimSpace(about) != "" {
		block("", "about", about)
	}
	if len(a.inputs) > 0 {
		b.WriteString("inputs:\n")
		for _, n := range slices.Sorted(mapKeys(a.inputs)) {
			b.WriteString("  " + n + ":\n")
			if n == "topic" && a.topic != "" && !strings.Contains(a.topic, "\n") {
				b.WriteString("    default: " + q(a.topic) + "\n")
			} else {
				b.WriteString("    type: text\n")
			}
		}
	} else if a.topic != "" {
		a.note(1, false, "No text used the topic, so there is no input for it.")
	}
	b.WriteString(rest)
	out, fs := Format(b.String())
	if out == "" {
		for _, f := range fs {
			if f.Level == "error" {
				return b.String(), a.notes, fmt.Errorf("the result still needs a change: %s", f)
			}
		}
	}
	slices.SortStableFunc(a.notes, func(x, y Note) int { return x.Line - y.Line })
	return out, a.notes, nil
}

type job struct {
	key, name, by, whole string
	line                 int
	n                    *yam.Node
}

type adopter struct {
	notes  []Note
	topic  string
	taken  map[string]string
	inputs map[string]bool
}

func (a *adopter) note(line int, taken bool, s string) {
	a.notes = append(a.notes, Note{line, taken, s})
}

func one(n *yam.Node) string {
	if n == nil || n.Kind != yam.Text {
		return ""
	}
	return strings.TrimSpace(n.Val)
}

// name turns any text into an allowed name that is not taken yet.
func (a *adopter) name(s, kind string) string {
	out := strings.TrimSuffix(FileName(strings.ReplaceAll(s, " ", "_")), ".yaml")
	r := []rune(out)
	out = strings.Trim(string(r[:min(34, len(r))]), "-_")
	if !NameForm.MatchString(out) {
		out = kind + "_" + strings.TrimLeft(out, "-_0123456789")
		if !NameForm.MatchString(out) {
			out = kind
		}
	}
	base := out
	for i := 2; a.taken[kind+"|"+strings.ToLower(out)] != ""; i++ {
		out = fmt.Sprintf("%s_%d", base, i)
	}
	a.taken[kind+"|"+strings.ToLower(out)] = out
	return out
}

// words reads a text and turns {topic} into an input.
func (a *adopter) words(p *yam.Pair, fill bool) string {
	if p.Value.Kind > yam.Text {
		a.note(p.Line, false, fmt.Sprintf("“%s” is not a text and was not taken over.", Short(p.Key, 40)))
		return ""
	}
	s := p.Value.Val
	if m := twoBrace.FindString(s); m != "" {
		a.note(p.Line, false, fmt.Sprintf("“%s” was taken out. Write a value of this program in its place.", Short(m, 40)))
		s = twoBrace.ReplaceAllString(s, "…")
	}
	s = strings.ReplaceAll(s, "{{", "{ {")
	return braces.ReplaceAllStringFunc(s, func(m string) string {
		n := braces.FindStringSubmatch(m)[1]
		if !fill {
			if n == "topic" {
				return "the topic"
			}
			return n
		}
		if !NameForm.MatchString(n) || len([]rune(n)) > 40 {
			return n
		}
		a.inputs[n] = true
		return "{{ inputs." + n + " }}"
	})
}
