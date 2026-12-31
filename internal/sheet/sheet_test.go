package sheet

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/imranbru99/praisonai-alternative-source-code/examples"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/yam"
)

const small = `sheet: Small
inputs:
  week: {type: number}
limits:
  cost: 0.10
agents:
  ann:
    role: Writer
    goal: Clear words
tasks:
  first:
    agent: ann
    do: Write about {{ inputs.week }}.
  second:
    text: Got {{ tasks.first.result }}
`

func ok(t *testing.T, text string) *Sheet {
	t.Helper()
	s, fs := Parse(text)
	if s == nil || Failed(fs) {
		t.Fatalf("%v\n%s", fs, text)
	}
	return s
}

func TestFindings(t *testing.T) {
	ok(t, small)
	tasks := func(x string) string { return "sheet: T\ntasks:\n" + x }
	for _, c := range []struct{ was, now, want string }{
		{"agent: ann", "agent: anne", "12:12 error: There is no agent “anne”. Did you mean “ann”?"},
		{"agent: ann\n", "agnet: ann\n", "12:5 error: “agnet” is not known in the task “first”. Did you mean “agent”?"},
		{"inputs.week", "inputs.weak", "13:21 error: There is no input “weak”. Did you mean “week”?"},
		{"tasks.first.result", "tasks.first", "15:15 error: “tasks.first” does not stand for a value. Write {{ tasks.first.result }}."},
		{"tasks.first.result", "tasks.second.result", "15:15 error: A task cannot use its own result."},
		{"tasks.first.result }}", "tasks.first.result", "15:15 error: The closing braces }} are missing."},
		{"cost: 0.10", "cost: 010", "5:9 error: “010” is not an amount in dollars such as 0.40. Leave out the zeros in front and write 10."},
		{"cost: 0.10", "cost: \"1\"", "5:9 error: “cost” has to be an amount in dollars such as 0.40, without quotes."},
		{"cost: 0.10", "cost: -1", "error: “-1” is not an amount"},
		{"cost: 0.10", "cost: 1e9", "error: “1e9” is not an amount"},
		{"cost: 0.10", "cost: .5", "error: “.5” is not an amount"},
		{"cost: 0.10", "cost: 1001", "error: One run can cost 1,000 dollars at most."},
		{"cost: 0.10", "minutes: 5", "4:1 error: This sheet asks a model but does not say what a run may cost."},
		{"cost: 0.10", "cost: 1\n  minutes: 0x10", "6:12 error: “0x10” is not a whole number."},
		{"cost: 0.10", "cost: 1\n  minutes: 1:30", "6:12 error"},
		{"cost: 0.10", "cost: 1\n  at_once: 9", "error: “at_once” has to be between 1 and 8."},
		{"role: Writer", "role: no", "8:11 hint: This is read as the word “no”."},
		{"goal: Clear words", "goal:", "9:10 error: “goal” has no value."},
		{"goal: Clear words", "goal: x\n    tools: [shell]", "10:13 error: There is no tool “shell”. There is: calculate, fetch, filter_table, read_table, read_text, total. No tool runs commands or code."},
		{"goal: Clear words", "goal: x\n    tools: [read_text]", "10:5 error: Its tools open papers, but it does not say which."},
		{"goal: Clear words", "goal: x\n    tools: [read_text]\n    reads: [../secret.md]", "11:13 error: “../secret.md” cannot be the name of a paper."},
		{"goal: Clear words", "goal: x\n    tools: [fetch]", "error: Its tool fetch needs the addresses it may open."},
		{"goal: Clear words", "goal: x\n    tools: [fetch]\n    hosts: [\"*.example.org\"]", "error: “*.example.org” is not the name of a host."},
		{"goal: Clear words", "goal: x\n    tools: [calculate]\n    reads: [a.md]", "error: No tool of this agent opens papers."},
		{"goal: Clear words", "goal: \"{{ inputs.week }}\"", "error: Values in {{ }} belong to a task, not to an agent."},
		{"do: Write about {{ inputs.week }}.", "do: x\n    cache: yes", "14:12 error: “cache” has to be true or false."},
		{"do: Write about {{ inputs.week }}.", "do: x\n    tries: 2", "error: A second try needs “expect”"},
		{"do: Write about {{ inputs.week }}.", "do: x\n    use: total", "11:3 error: The task “first” needs exactly one of do, use and text."},
		{"do: Write about {{ inputs.week }}.", "do: x\n    each: inputs.week", "14:5 error: “each” needs “most”"},
		{"do: Write about {{ inputs.week }}.", "do: x\n    each: inputs.week\n    most: 3", "14:11 error: The input “week” is not a list. Give it type: lines."},
		{"do: Write about {{ inputs.week }}.", "do: \"{{ item }}\"", "error: item is only known in a task with each."},
		{"do: Write about {{ inputs.week }}.", "do: \"{{ last }}\"", "error: last is only known in a task with repeat."},
		{"do: Write about {{ inputs.week }}.", "do: x\n    when: result == 1", "error: result is only known in expect and until."},
		{"do: Write about {{ inputs.week }}.", "do: x\n    when: week > 3", "14:11 error: “week” is not known here."},
		{"do: Write about {{ inputs.week }}.", "do: x\n    when: inputs.week = 3", "error: “when” is not understood. To compare, write == with two signs."},
		{"do: Write about {{ inputs.week }}.", "do: x\n    when: \"{{ inputs.week }} > 3\"", "Braces are not needed here."},
		{"do: Write about {{ inputs.week }}.", "do: x\n    save: ../a.md", "error: “../a.md” cannot be the name of a file."},
		{"do: Write about {{ inputs.week }}.", "do: x\n    save: run.sh", "error: “run.sh” cannot be the name of a file."},
		{"do: Write about {{ inputs.week }}.", "do: x\n    after: [second]", "11:1 error: These tasks wait for each other: first → second → first."},
		{"do: Write about {{ inputs.week }}.", "do: x\n    expect: {as: json, fields: {n: int}}", "error: The type of “n” is not known."},
		{"do: Write about {{ inputs.week }}.", "do: x\n    expect: {min_words: 9, max_words: 3}", "error: The smallest number is larger than the largest."},
		{"  second:", "  First:", "error: “First” and “first” differ only in capital letters."},
		{"  second:", "  2nd:", "error: “2nd” cannot be the name of a task."},
		{"sheet: Small", "sheet: Small\nresult: frist", "2:9 error: There is no task “frist”. Did you mean “first”?"},
		{"sheet: Small", "sheet: Small\nabout: The key is s" + "k-abcdefghijklmnop1234", "2:19 error: This looks like a password or a key."},
		{"sheet: Small", "sheet: Small\nabout: 'api_key: 12345678abc'", "error: This looks like a password or a key."},
		{small, tasks("  a:\n    use: read_table\n    with: {paper: a.csv, where: 'minutes > \"x'}\n"), "5:33 error: “where” is not understood. The closing quote is missing."},
		{small, tasks("  a:\n    use: read_table\n    with: {paper: \"{{ inputs.x }}\"}\n"), "error: “{{ inputs.x }}” cannot be the name of a paper. The name has to be written out"},
		{small, tasks("  a:\n    use: read_table\n    with: {papre: a.csv}\n"), "error: The tool read_table has no “papre”. Did you mean “paper”?"},
		{small, tasks("  a:\n    use: fetch\n    with: {url: \"https://{{ inputs.x }}/\"}\n"), "error: The host of the address has to be written out."},
		{small, tasks("  a:\n    use: fetch\n    with: {url: \"https://example.org{{ inputs.x }}\"}\n"), "error: The host of the address has to be written out."},
		{small, tasks("  a:\n    use: fetch\n    with: {url: \"file:///etc/passwd\"}\n"), "error: The host of the address has to be written out."},
		{small, tasks("  a:\n    use: calculate\n    with: {expression: 010 + 1}\n"), ""},
		{small, tasks("  a:\n    use: calculate\n    with: {expression: exec(1)}\n"), "error: “expression” is not understood."},
		{small, tasks("  a: {text: hi}\n  b: {text: hi, tries: 2}\n"), "error: “tries” belongs to tasks of an agent."},
		{small, "sheet: T\n", "error: “tasks” is missing in the file."},
		{small, "[a]\n", "1:1 error: A name was expected here."},
		{small, "sheet: T\ntasks:\n  a: {text: &x hi}\n", "3:13 error"},
	} {
		if !strings.Contains(small, c.was) {
			t.Fatal(c.was)
		}
		_, fs := Parse(strings.Replace(small, c.was, c.now, 1))
		all := []string{}
		for _, f := range fs {
			all = append(all, f.String())
		}
		got := strings.Join(all, "\n")
		if c.want == "" && Failed(fs) || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%q\nwanted %s\ngot    %s", c.now, c.want, got)
		}
	}
}

// Whatever stands in a file, the checker answers and never breaks.
func TestCheckerNeverBreaks(t *testing.T) {
	all := []string{small}
	for _, n := range []string{"harbour-digest.yaml", "notice-to-crews.yaml", "visitor-questions.yaml", "overdue-invoices.yaml"} {
		b, _ := examples.FS.ReadFile(n)
		all = append(all, string(b))
	}
	for _, text := range all {
		ls := strings.Split(text, "\n")
		for i := range ls {
			for _, put := range []string{"", "  x", "- a", "a: [", ls[len(ls)/2], strings.TrimSpace(ls[i]), strings.Replace(ls[i], ":", ": {} #", 1), strings.Replace(ls[i], ": ", ":\n      - ", 1), strings.Split(ls[i], ":")[0] + ":"} {
				c := append(append(append([]string{}, ls[:i]...), put), ls[i+1:]...)
				src := strings.Join(c, "\n")
				s, fs := Parse(src)
				if s != nil && !Failed(fs) {
					out, _ := Format(src)
					again, fs := Format(out)
					if again != out || Failed(fs) {
						t.Fatalf("not stable:\n%s\n%v", out, fs)
					}
					if len(Compare(ok(t, src), ok(t, out))) > 1 || Widens(Compare(ok(t, src), ok(t, out))) {
						t.Fatalf("the formatter changed the meaning: %v", Compare(ok(t, src), ok(t, out)))
					}
				}
				for _, f := range fs {
					if f.Line < 1 || f.Col < 1 || f.Line > len(c)+4 {
						t.Fatalf("%v\n%s", f, src)
					}
				}
			}
		}
	}
}

func says(cs []Change) string {
	out := []string{}
	for _, c := range cs {
		out = append(out, c.Kind+": "+c.Text)
	}
	return strings.Join(out, "\n")
}

func TestCompare(t *testing.T) {
	base := ok(t, small)
	if w := says(Compare(nil, base)); !strings.Contains(w, "wider: It asks the default model.") || !strings.Contains(w, "wider: One run may cost up to $0.10.") || !strings.Contains(w, "What stands in the input “week” can now reach the default model.") {
		t.Error(w)
	}
	if c := Compare(nil, ok(t, "sheet: T\ntasks:\n  a: {text: hi}\n")); Widens(c) {
		t.Error(c)
	}
	if c := Compare(nil, ok(t, "sheet: T\ntasks:\n  a: {use: read_text, with: {paper: a.md}}\n")); !Widens(c) {
		t.Error(c)
	}
	for _, c := range []struct {
		was, now, want string
		wide           bool
	}{
		{"cost: 0.10", "cost: 0.20", "wider: One run may cost up to $0.20 instead of $0.10.", true},
		{"cost: 0.10", "cost: 0.05", "narrower: One run may only cost up to $0.05 instead of $0.10.", false},
		{"cost: 0.10", "cost: 0.10\n  requests: 51", "wider: One run may send up to 51 requests instead of 50 requests.", true},
		{"cost: 0.10", "cost: 0.10\n  minutes: 16", "wider: One run may take up to 16 minutes instead of 15 minutes.", true},
		{"goal: Clear words", "goal: Clear words\n    tools: [calculate]", "wider: The agent “ann” gets the tool calculate.", true},
		{"goal: Clear words", "goal: Clear words\n    tools: [read_text]\n    reads: [pay.csv]", "wider: What stands in the paper “pay.csv” can now reach the default model.", true},
		{"goal: Clear words", "goal: Clear words\n    tools: [fetch]\n    hosts: [example.org]", "wider: What stands in the input “week” can now reach the host example.org, inside of an address.", true},
		{"goal: Clear words", "goal: Clear words\n    model: big", "wider: It asks the model “big”.", true},
		{"goal: Clear words", "goal: Kind words", "other: The agent “ann” has a different goal.", false},
		{"Write about", "Sing about", "other: The task “first” has a different text.", false},
		{"text: Got", "save: x.md\n    text: Got", "other: The task “second” has a different file name.", false},
		{"sheet: Small", "# hello\nsheet:   Small", "other: Only comments, spaces or the order of the lines changed.", false},
		{"  week: {type: number}", "  week: {type: number}\n  more: {optional: true}", "other: The form asks for “more”.", false},
	} {
		now := ok(t, strings.Replace(small, c.was, c.now, 1))
		cs := Compare(base, now)
		if !strings.Contains(says(cs), c.want) || Widens(cs) != c.wide {
			t.Errorf("%q\nwanted %s\ngot    %s", c.now, c.want, says(cs))
		}
		back := Compare(now, base)
		if c.wide && c.now != "goal: Clear words\n    model: big" && Widens(back) {
			t.Errorf("going back from %q widens: %s", c.now, says(back))
		}
		if len(Compare(now, now)) != 0 {
			t.Error("a version differs from itself")
		}
	}
	// a paper that was only read by a tool now goes to a model by a detour
	two := "sheet: T\nlimits: {cost: 1}\nagents:\n  a: {role: r, goal: g}\ntasks:\n  pay: {use: read_text, with: {paper: pay.csv}}\n  middle: {text: \"%s\"}\n  say: {agent: a, do: \"{{ tasks.middle.result }}\"}\n"
	cs := says(Compare(ok(t, fmt.Sprintf(two, "nothing")), ok(t, fmt.Sprintf(two, "{{ tasks.pay.result }}"))))
	if !strings.Contains(cs, "wider: What stands in the paper “pay.csv” can now reach the default model.") {
		t.Error(cs)
	}
}

func TestLines(t *testing.T) {
	for _, c := range [][2]string{{"a\nb\nc\nd\ne\nf\ng\nh\ni\n", "a\nb\nc\nd\nX\nf\ng\nh\ni\nj\n"}, {"", "a\n"}, {"a\n", ""}, {"x\ny\n", "y\nx\n"}} {
		was, now := []string{}, []string{}
		for _, l := range Lines(c[0], c[1]) {
			switch l.Kind {
			case "old":
				was = append(was, l.Text)
			case "new":
				now = append(now, l.Text)
			case "same":
				if strings.Split(c[0], "\n")[l.Old-1] != l.Text || strings.Split(c[1], "\n")[l.New-1] != l.Text {
					t.Error(c, l)
				}
			}
		}
		if len(was)+len(now) == 0 {
			t.Error(c)
		}
	}
}

func TestInputs(t *testing.T) {
	s := ok(t, "sheet: T\ninputs:\n  n: {type: number, max: 10}\n  d: {type: date, optional: true}\n  y: {type: yes-no, default: false}\n  c: {type: choice, choices: [a, b], default: a}\n  t: {max: 3, default: Grö}\ntasks:\n  x: {text: \"{{ inputs.n }}\"}\n")
	in, err := s.Fill(map[string]string{"n": " 7.5 "})
	if err != nil || fmt.Sprint(in) != "map[c:a d: n:7.5 t:Grö y:no]" {
		t.Error(in, err)
	}
	for k, v := range map[string]string{"n": "11", "d": "2026-02-30", "y": "true", "c": "A", "t": "four", "z": "1"} {
		all := map[string]string{"n": "1"}
		all[k] = v
		if _, err := s.Fill(all); err == nil {
			t.Errorf("%s = %s was accepted", k, v)
		}
	}
	for _, v := range []string{"", "x", "1e3", "NaN", "1\n2", "0x1"} {
		if _, err := s.Fill(map[string]string{"n": v}); err == nil {
			t.Errorf("n = %q was accepted", v)
		}
	}
}

func TestSums(t *testing.T) {
	v := func(r Ref) (string, bool) {
		return map[string]string{"inputs.a": "0.1", "inputs.b": "0.2", "tasks.x.count": "3", "inputs.s": "İstanbul"}[r.String()], true
	}
	for in, want := range map[string]string{"inputs.a + inputs.b": "0.3", "10 / 4": "2.5", "2 + 3 * 4": "14", "(2 + 3) * -4": "-20", "1 / 3": "0.3333333333", "tasks.x.count - 5": "-2", "1 / 0": "This divides by zero.", "inputs.s + 1": "A number was expected, but inputs.s is “İstanbul”."} {
		e, err := ParseSum(in)
		if err != nil {
			t.Fatal(in, err)
		}
		got, err := e.Sum(v, -1)
		if err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("%s = %s, wanted %s", in, got, want)
		}
	}
	for in, want := range map[string]bool{"inputs.a < 1 and not inputs.b > 1": true, "inputs.s contains \"stan\"": true, "tasks.x.count == 3.0": true, "inputs.s > 5": false, "1 == 2 or 2 == 2": true} {
		e, err := ParseCondition(in)
		if err != nil {
			t.Fatal(in, err)
		}
		if got, err := e.True(v); err != nil || got != want {
			t.Error(in, got, err)
		}
	}
	for _, in := range []string{"", "1 +", "(1", "a b", "1 < 2 < 3", strings.Repeat("(", 100) + "1" + strings.Repeat(")", 100), "\"a\" + 1 == 2", "système(1) == 2"} {
		if _, err := ParseCondition(in); err == nil {
			t.Error(in, "was accepted")
		}
	}
}

func TestTables(t *testing.T) {
	tb, err := ReadTable("ship;minutes\n\"Good; Hope\";12,5\nTern;3\n")
	if err != nil || len(tb.Rows) != 2 || tb.Rows[0][0] != "Good; Hope" {
		t.Fatal(tb, err)
	}
	for _, x := range []string{"", "a,a\n1,2\n", "a,b\n1\n", "a,\n1,2\n"} {
		if tb, err := ReadTable(x); err == nil {
			t.Errorf("%q was read as %v", x, tb)
		}
	}
	tb, _ = ReadTable("a,n\nx,1.10\ny,2.20\nx,3\n")
	for how, want := range map[string]string{"sum": "6.3", "count": "3"} {
		if got, err := tb.Total("n", how, ""); err != nil || got != want {
			t.Error(how, got, err)
		}
	}
	if got, err := tb.Total("n", "sum", "a"); err != nil || !strings.Contains(got, "x,4.1\ny,2.2") {
		t.Error(got, err)
	}
}

const theirs = `framework: crewai
topic: tides in small harbours
roles:
  researcher:
    role: Researcher
    goal: Find facts about {topic}
    backstory: You know every library.
    allow_delegation: false
    tools:
      - 'InternetSearchTool'
    tasks:
      find_facts:
        description: Collect facts about {topic}.
        expected_output: A list of ten facts.
  narrative_writer:
    role: Writer
    goal: Tell it well
    backstory: |
      You write short.
      You like {{ braces }}.
    tasks:
      write_story:
        description: Write a page about {topic}.
        expected_output: One page.
        context: [find_facts]
        async_execution: true
dependencies: []
`

func TestAdopt(t *testing.T) {
	out, notes, err := Adopt(theirs)
	if err != nil {
		t.Fatal(err, out)
	}
	s := ok(t, out)
	if s.Agent("narrative_writer") == nil || s.Task("write_story").Deps[0] != "find_facts" || s.Inputs[0].Default != "tides in small harbours" {
		t.Error(out)
	}
	left := ""
	for _, n := range notes {
		if !n.Taken {
			left += fmt.Sprintf("%d %s\n", n.Line, n.Text)
		}
	}
	for _, w := range []string{"1 framework: crewai has no meaning", "8 “allow_delegation”", "10 The tool “InternetSearchTool” is not known.", "“{{ braces }}” was taken out", "27 “dependencies” was not taken over"} {
		if !strings.Contains(left, w) {
			t.Errorf("not named: %s\n%s", w, left)
		}
	}
	out, _, err = Adopt("agents:\n  helper one:\n    instructions: Be brief.\n  helper-two:\n    name: Second\n    goal: Check\nsteps:\n  - agent: helper one\n    action: Say hello to {name}.\n  - agent: nobody\n    action: Check it.\n")
	if err != nil {
		t.Fatal(err, out)
	}
	if s := ok(t, out); s.Task("step_1").Agent != "helper_one" || s.Task("step_2").Deps[0] != "step_1" || s.Inputs[0].Name != "name" {
		t.Error(out)
	}
	for _, x := range []string{"", "a: 1\n", "agents: &x {}\n", "roles: []\n", "agents:\n  a: 5\n"} {
		if out, _, err := Adopt(x); err == nil && x != "agents:\n  a: 5\n" {
			t.Errorf("%q became\n%s", x, out)
		}
	}
}

// against checks a value against the parts of JSON schema that Schema uses.
func against(root, sc map[string]any, v any) string {
	if r, ok := sc["$ref"].(string); ok {
		return against(root, root["$defs"].(map[string]any)[strings.TrimPrefix(r, "#/$defs/")].(map[string]any), v)
	}
	kind := "null"
	switch v.(type) {
	case string:
		kind = "string"
	case float64:
		kind = "number"
	case bool:
		kind = "boolean"
	case []any:
		kind = "array"
	case map[string]any:
		kind = "object"
	}
	if want := fmt.Sprint(sc["type"]); sc["type"] != nil && !strings.Contains(want, kind) && !(want == "integer" && kind == "number") {
		return fmt.Sprintf("%v is no %s", v, want)
	}
	if e, ok := sc["enum"].([]any); ok && !slices.Contains(e, v) {
		return fmt.Sprintf("%v is not among %v", v, e)
	}
	if n, ok := v.(float64); ok && sc["maximum"] != nil && (n > sc["maximum"].(float64) || n < sc["minimum"].(float64)) {
		return fmt.Sprint(n, " is out of bounds")
	}
	if l, ok := v.([]any); ok && sc["items"] != nil {
		for _, x := range l {
			if e := against(root, sc["items"].(map[string]any), x); e != "" {
				return e
			}
		}
	}
	o, isMap := v.(map[string]any)
	if isMap {
		props, _ := sc["properties"].(map[string]any)
		for k, x := range o {
			p, known := props[k].(map[string]any)
			if !known {
				if sc["additionalProperties"] == false {
					return k + " is not known"
				}
				p, known = sc["additionalProperties"].(map[string]any)
			}
			if known {
				if e := against(root, p, x); e != "" {
					return k + ": " + e
				}
			}
		}
		req, _ := sc["required"].([]any)
		for _, k := range req {
			if _, has := o[k.(string)]; !has {
				return k.(string) + " is missing"
			}
		}
	}
	all, _ := sc["allOf"].([]any)
	for _, a := range all {
		x := a.(map[string]any)
		if c, ok := x["if"].(map[string]any); ok {
			use := c["properties"].(map[string]any)["use"].(map[string]any)["const"]
			if o["use"] != use {
				continue
			}
			x = x["then"].(map[string]any)
		}
		if e := against(root, x, v); e != "" {
			return e
		}
	}
	if one, ok := sc["oneOf"].([]any); ok {
		n := 0
		for _, a := range one {
			if against(root, a.(map[string]any), v) == "" {
				n++
			}
		}
		if n != 1 {
			return fmt.Sprint(n, " of the ways fit")
		}
	}
	return ""
}

// plain turns a file into the values another program would read.
func plain(n *yam.Node) any {
	switch n.Kind {
	case yam.Map:
		o := map[string]any{}
		for _, p := range n.Pairs {
			o[p.Key] = plain(p.Value)
		}
		return o
	case yam.List:
		l := []any{}
		for _, i := range n.Items {
			l = append(l, plain(i.Value))
		}
		return l
	case yam.Text:
		var x any
		if n.Style == 0 && n.Raw && json.Unmarshal([]byte(n.Val), &x) == nil {
			return x
		}
		return n.Val
	}
	return nil
}

// The schema for editors accepts what the checker accepts, and refuses the usual slips.
func TestSchema(t *testing.T) {
	var root map[string]any
	if err := json.Unmarshal(Schema(), &root); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"", "harbour-digest.yaml", "notice-to-crews.yaml", "visitor-questions.yaml", "overdue-invoices.yaml"} {
		text := small
		if n != "" {
			b, _ := examples.FS.ReadFile(n)
			text = string(b)
		}
		if e := against(root, root, plain(ok(t, text).Doc.Root)); e != "" {
			t.Error(n, e)
		}
	}
	for _, c := range [][2]string{{"agent: ann", "agnet: ann"}, {"goal: Clear words", "goal: x\n    tools: [shell]"}, {"    do: Write", "    text: x\n    do: Write"}, {"cost: 0.10", "cost: true"}} {
		s, fs := Parse(strings.Replace(small, c[0], c[1], 1))
		if !Failed(fs) || against(root, root, plain(s.Doc.Root)) == "" {
			t.Error(c[1], "was accepted")
		}
	}
}
