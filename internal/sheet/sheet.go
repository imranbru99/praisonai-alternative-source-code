// Package sheet understands the file that describes a team of agents: it checks it,
// explains it, compares two versions and draws up the plan of a run.
package sheet

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/imranbru99/praisonai-alternative-source-code/internal/yam"
)

// Finding is something the checker has to say about a place in the file.
type Finding struct {
	Line  int    `json:"line"`
	Col   int    `json:"column"`
	Level string `json:"level"` // error or hint
	Msg   string `json:"message"`
	Fix   string `json:"fix,omitempty"`
}

func (f Finding) String() string {
	s := fmt.Sprintf("%d:%d %s: %s", f.Line, f.Col, f.Level, f.Msg)
	if f.Fix != "" {
		s += " " + f.Fix
	}
	return s
}

// Sheet is a checked file.
type Sheet struct {
	Name, About, Model, Result string
	Inputs                     []*Input
	Limits                     Limits
	Agents                     []*Agent
	Tasks                      []*Task
	Tests                      []*Test
	Text                       string
	Doc                        *yam.Doc
}

// Input is a value somebody fills in.
type Input struct {
	Name, Type, Ask, Default string
	HasDefault, Optional     bool
	Choices                  []string
	Max                      int64
	Line                     int
}

// Limits of one run. Cost is in millionths of a dollar.
type Limits struct {
	Cost                                 int64
	HasCost                              bool
	Requests, Minutes, AtOnce, PromptMax int64
	Line                                 int
}

// Agent works on tasks with a model.
type Agent struct {
	Name, Role, Goal, Rules, Model string
	Tools, Reads, Hosts            []string
	Requests, AnswerTokens         int64
	Temperature                    *float64
	Line, End                      int
}

// Arg is one thing a tool is given.
type Arg struct {
	Key  Key
	Text Template
	List []string
	Expr *Expr
	Num  int64
}

// Task is one piece of work.
type Task struct {
	Name, Agent, Use, Save string
	Do                     Template // also the text of a task without agent
	Plain                  bool     // a text without a model
	With                   map[string]*Arg
	After, Deps            []string
	When, Until            *Expr
	Each                   *Ref
	Most, Rounds, Tries    int64
	Cache                  bool
	Expect                 *Expect
	Line, End              int
}

// Field is a named value with a type.
type Field struct{ Name, Type string }

// Expect says what a result has to be like.
type Expect struct {
	As                                     string
	Fields                                 []Field
	MinWords, MaxWords, MinLines, MaxLines int64
	Contains, Lacks                        []Template
	NumbersFrom                            []string
	Holds                                  *Expr
	Line                                   int
}

// Test is an example inside the file.
type Test struct {
	Name                  string
	Inputs, Papers, Pages map[string]string
	Answers               map[string][]string
	Expect                []Outcome
	Line                  int
}

// Outcome is what a test expects of one task.
type Outcome struct {
	Task            string
	Skipped, Failed *bool
	Requests        *int64
	Equals          *string
	Contains, Lacks []string
	Line            int
}

// Part is a piece of a template: fixed words or a reference.
type Part struct {
	Text string
	Ref  *Ref
}

// Template is a text with values in it.
type Template []Part

// Refs lists the references of a template.
func (t Template) Refs() (out []Ref) {
	for _, p := range t {
		if p.Ref != nil {
			out = append(out, *p.Ref)
		}
	}
	return out
}

// Fill puts the values in. What a value contains is never read as a template again.
func (t Template) Fill(v Values) (string, error) {
	var b strings.Builder
	for _, p := range t {
		if p.Ref == nil {
			b.WriteString(p.Text)
			continue
		}
		s, ok := v(*p.Ref)
		if !ok {
			return "", fmt.Errorf("there is no value for %s", p.Ref)
		}
		b.WriteString(s)
	}
	return b.String(), nil
}

// Agent finds an agent by its name.
func (s *Sheet) Agent(n string) *Agent {
	for _, a := range s.Agents {
		if a.Name == n {
			return a
		}
	}
	return nil
}

// Task finds a task by its name.
func (s *Sheet) Task(n string) *Task {
	for _, t := range s.Tasks {
		if t.Name == n {
			return t
		}
	}
	return nil
}

// ModelOf is the connection an agent uses. An empty text stands for the default one.
func (s *Sheet) ModelOf(a *Agent) string {
	if a.Model != "" {
		return a.Model
	}
	return s.Model
}

// Models lists the connections that tasks of this sheet use.
func (s *Sheet) Models() []string {
	out := []string{}
	for _, t := range s.Tasks {
		if a := s.Agent(t.Agent); a != nil && !slices.Contains(out, s.ModelOf(a)) {
			out = append(out, s.ModelOf(a))
		}
	}
	slices.Sort(out)
	return out
}

// Papers lists the papers this sheet can open.
func (s *Sheet) Papers() []string {
	out := []string{}
	for _, t := range s.Tasks {
		for _, p := range s.reads(t) {
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	slices.Sort(out)
	return out
}

// reads lists the papers a task can open.
func (s *Sheet) reads(t *Task) []string {
	if a := s.Agent(t.Agent); a != nil {
		return a.Reads
	}
	if g := t.With["paper"]; g != nil {
		return []string{lit(g.Text)}
	}
	return nil
}

// HostsOf lists the addresses a task can open.
func (s *Sheet) HostsOf(t *Task) []string {
	if a := s.Agent(t.Agent); a != nil {
		return a.Hosts
	}
	if g := t.With["url"]; g != nil {
		if u, err := url.Parse(firstText(g.Text)); err == nil {
			return []string{strings.ToLower(u.Hostname())}
		}
	}
	return nil
}

func lit(t Template) string {
	if len(t) == 1 && t[0].Ref == nil {
		return t[0].Text
	}
	return ""
}

func firstText(t Template) string {
	if len(t) > 0 {
		return t[0].Text
	}
	return ""
}

type reader struct {
	finds []Finding
	src   []string
}

func (r *reader) say(level string, line, col int, msg, fix string) {
	if len(r.finds) < 60 {
		r.finds = append(r.finds, Finding{line, col, level, msg, fix})
	}
}

func (r *reader) wrong(n *yam.Node, msg, fix string)    { r.say("error", n.Line, n.Col, msg, fix) }
func (r *reader) hint(n *yam.Node, msg, fix string)     { r.say("hint", n.Line, n.Col, msg, fix) }
func (r *reader) wrongKey(p *yam.Pair, msg, fix string) { r.say("error", p.Line, p.Col, msg, fix) }

// Failed reports whether there is an error among the findings.
func Failed(fs []Finding) bool {
	return slices.ContainsFunc(fs, func(f Finding) bool { return f.Level == "error" })
}

// NameForm is the form of a name of an agent, a task or an input.
var NameForm = regexp.MustCompile(`^\pL[\pL\pM\pN_]*(-[\pL\pM\pN_]+)*$`)

// PaperForm is the form of the name of a paper or of a saved result.
var PaperForm = regexp.MustCompile(`^[\pL\pN_][\pL\pM\pN _()-]*(\.[\pL\pN_()-]+)*\.(md|txt|csv|tsv|json|html|log|yaml|yml)$`)

const nameHelp = "A name begins with a letter and has only letters, digits, _ and - after it."

// map_ reads the known names of a part of the file.
func (r *reader) part(n *yam.Node, what, title string) map[string]*yam.Pair {
	out := map[string]*yam.Pair{}
	if n.Kind != yam.Map {
		if n.Kind == yam.Empty {
			r.wrong(n, title+" is empty.", "It needs lines such as "+Keys[what][0].Name+": …")
		} else {
			r.wrong(n, title+" has to be a group of “name: value” lines.", "")
		}
		return out
	}
	for _, p := range n.Pairs {
		if !slices.ContainsFunc(Keys[what], func(k Key) bool { return k.Name == p.Key }) {
			r.wrongKey(p, fmt.Sprintf("“%s” is not known in %s.", p.Key, title), choose(p.Key, names(Keys[what])))
			continue
		}
		out[p.Key] = p
	}
	for _, k := range Keys[what] {
		if k.Must && out[k.Name] == nil {
			r.wrong(n, fmt.Sprintf("“%s” is missing in %s.", k.Name, title), k.Help)
		}
	}
	return out
}

var otherYes = regexp.MustCompile(`(?i)^(yes|no|on|off|y|n|null|~)$`)

func (r *reader) text(p *yam.Pair) string {
	if p == nil {
		return ""
	}
	v := p.Value
	if v.Kind != yam.Text {
		if v.Kind == yam.Empty {
			r.wrong(v, fmt.Sprintf("“%s” has no value.", p.Key), "Write something behind the colon, or remove the line.")
		} else {
			r.wrong(v, fmt.Sprintf("“%s” has to be a text.", p.Key), "")
		}
		return ""
	}
	r.word(v)
	if strings.TrimSpace(v.Val) == "" {
		r.wrong(v, fmt.Sprintf("“%s” is an empty text.", p.Key), "")
	}
	return v.Val
}

// word warns when other programs would not read a text here.
func (r *reader) word(v *yam.Node) {
	if v.Style == 0 && otherYes.MatchString(v.Val) {
		r.hint(v, fmt.Sprintf("This is read as the word “%s”. Other programs read a yes, a no or nothing here.", v.Val), "The formatter puts quotes around it, then it is the same for all.")
	}
}

func (r *reader) plainNumber(p *yam.Pair, form *regexp.Regexp, say string) (string, bool) {
	v := p.Value
	if v.Kind != yam.Text {
		r.wrong(v, fmt.Sprintf("“%s” has to be %s.", p.Key, say), "")
		return "", false
	}
	if v.Style != 0 {
		r.wrong(v, fmt.Sprintf("“%s” has to be %s, without quotes.", p.Key, say), "")
		return "", false
	}
	if !form.MatchString(v.Val) {
		fix := ""
		if t := strings.TrimLeft(v.Val, "0"); t != v.Val && t != "" && form.MatchString(t) {
			fix = "Leave out the zeros in front and write " + t + ". Some programs would read another number here."
		}
		r.wrong(v, fmt.Sprintf("“%s” is not %s.", Short(v.Val, 40), say), fix)
		return "", false
	}
	v.Raw = true
	return v.Val, true
}

var (
	wholeForm   = regexp.MustCompile(`^(0|[1-9]\d{0,8})$`)
	decimalForm = regexp.MustCompile(`^(0|[1-9]\d{0,5})(\.\d{1,6})?$`)
	signedForm  = regexp.MustCompile(`^-?(0|[1-9]\d{0,30})(\.\d{1,30})?$`)
)

// num reads a whole number within the bounds that the list of keys gives.
func (r *reader) num(p *yam.Pair, ks []Key, def int64) int64 {
	if p == nil {
		return def
	}
	lo, hi := bounds(ks, p.Key)
	s, ok := r.plainNumber(p, wholeForm, "a whole number")
	if !ok {
		return def
	}
	n, _ := strconv.ParseInt(s, 10, 64)
	if n < lo || n > hi {
		r.wrong(p.Value, fmt.Sprintf("“%s” has to be between %d and %d.", p.Key, lo, hi), "")
		return def
	}
	return n
}

func bounds(ks []Key, name string) (lo, hi int64) {
	for _, k := range ks {
		if k.Name == name {
			_, b, _ := strings.Cut(k.Type, ":")
			a, z, _ := strings.Cut(b, "-")
			lo, _ = strconv.ParseInt(a, 10, 64)
			hi, _ = strconv.ParseInt(z, 10, 64)
		}
	}
	return lo, hi
}

func (r *reader) flag(p *yam.Pair) bool {
	if p == nil {
		return false
	}
	v := p.Value
	if v.Kind == yam.Text && v.Style == 0 && (v.Val == "true" || v.Val == "false") {
		v.Raw = true
		return v.Val == "true"
	}
	r.wrong(v, fmt.Sprintf("“%s” has to be true or false.", p.Key), "Words such as yes, no, on and off are read differently by different programs.")
	return false
}

func (r *reader) list(p *yam.Pair) []*yam.Node {
	if p == nil {
		return nil
	}
	v := p.Value
	if v.Kind != yam.List {
		fix := ""
		if v.Kind == yam.Text {
			fix = "Write [" + yam.Scalar(v, true) + "]."
		}
		r.wrong(v, fmt.Sprintf("“%s” has to be a list.", p.Key), fix)
		return nil
	}
	out := []*yam.Node{}
	for _, it := range v.Items {
		if it.Value.Kind != yam.Text || strings.TrimSpace(it.Value.Val) == "" {
			r.wrong(it.Value, fmt.Sprintf("The entries of “%s” have to be texts.", p.Key), "")
			continue
		}
		r.word(it.Value)
		if slices.ContainsFunc(out, func(o *yam.Node) bool { return o.Val == it.Value.Val }) {
			r.wrong(it.Value, fmt.Sprintf("“%s” stands twice in this list.", Short(it.Value.Val, 40)), "")
			continue
		}
		out = append(out, it.Value)
	}
	return out
}

func vals(ns []*yam.Node) []string {
	out := []string{}
	for _, n := range ns {
		out = append(out, n.Val)
	}
	return out
}

// option reads one of a few words.
func (r *reader) option(p *yam.Pair, ks []Key, def string) string {
	if p == nil {
		return def
	}
	s := r.text(p)
	for _, k := range ks {
		if k.Name == p.Key {
			all := strings.Split(strings.TrimPrefix(k.Type, "word:"), "|")
			if s != "" && !slices.Contains(all, s) {
				r.wrong(p.Value, fmt.Sprintf("“%s” cannot be “%s”.", p.Key, Short(s, 40)), choose(s, all))
				return def
			}
		}
	}
	return s
}

// place finds the line and column of a part of a text.
func (r *reader) place(n *yam.Node, at int) (int, int) {
	if n.Style == '|' {
		line := n.Line + 1 + strings.Count(n.Val[:at], "\n")
		start := strings.LastIndexByte(n.Val[:at], '\n') + 1
		full, _, _ := strings.Cut(n.Val[start:], "\n")
		if line <= len(r.src) {
			l := r.src[line-1]
			if i := strings.Index(l, full); i >= 0 && full != "" {
				return line, utf8.RuneCountInString(l[:i+at-start]) + 1
			}
		}
		return line, 1
	}
	if n.Style == '>' {
		word, _, _ := strings.Cut(n.Val[at:], " ")
		for i := n.Line; i < len(r.src); i++ {
			if k := strings.Index(r.src[i], word); k >= 0 {
				return i + 1, utf8.RuneCountInString(r.src[i][:k]) + 1
			}
		}
		return n.Line, n.Col
	}
	col := n.Col + utf8.RuneCountInString(n.Val[:at])
	if n.Style != 0 {
		col++
	}
	return n.Line, col
}

// template reads the braces of a text.
func (r *reader) template(n *yam.Node) Template {
	out, s, off := Template{}, n.Val, 0
	for {
		i := strings.Index(s[off:], "{{")
		if i < 0 {
			if off < len(s) || len(out) == 0 {
				out = append(out, Part{Text: s[off:]})
			}
			return out
		}
		i += off
		if i > off {
			out = append(out, Part{Text: s[off:i]})
		}
		line, col := r.place(n, i)
		j := strings.Index(s[i:], "}}")
		if j < 0 {
			r.say("error", line, col, "The closing braces }} are missing.", "")
			return out
		}
		name := strings.TrimSpace(s[i+2 : i+j])
		ref, ok := parseRef(name)
		if !ok {
			fix := "Known are inputs.NAME, tasks.NAME.result, tasks.NAME.count, item, last and run.date."
			if rest, is := strings.CutPrefix(name, "tasks."); is && !strings.Contains(rest, ".") {
				fix = "Write {{ tasks." + rest + ".result }}."
			}
			r.say("error", line, col, fmt.Sprintf("“%s” does not stand for a value.", Short(name, 60)), fix)
		} else {
			ref.Line, ref.Col = line, col
			out = append(out, Part{Ref: &ref})
		}
		off = i + j + 2
	}
}

// expr reads a condition or a sum.
func (r *reader) expr(p *yam.Pair, sum bool) *Expr {
	if p == nil {
		return nil
	}
	s := r.text(p)
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parse := ParseCondition
	if sum {
		parse = ParseSum
		if _, ok := Number(s); ok && p.Value.Style == 0 {
			p.Value.Raw = signedForm.MatchString(s)
		}
	}
	e, err := parse(strings.TrimSpace(s))
	if err != nil {
		r.wrong(p.Value, fmt.Sprintf("“%s” is not understood. %s", p.Key, err), "")
		return nil
	}
	e.Line, e.Col = p.Value.Line, p.Value.Col
	return e
}

// last is the last line that belongs to a value.
func last(n *yam.Node) int {
	l := n.Line
	if n.Style == '|' {
		l += strings.Count(strings.TrimSuffix(n.Val, "\n"), "\n") + 1
	}
	for _, p := range n.Pairs {
		l = max(l, p.Line, last(p.Value))
	}
	for _, i := range n.Items {
		l = max(l, last(i.Value))
	}
	return l
}

var secretForms = []*regexp.Regexp{
	regexp.MustCompile(`\bsk[-_][A-Za-z0-9_-]{16,}`), regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{16,}`), regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/-]{16,}`), regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY`), regexp.MustCompile(`(?i)\b(password|passwd|api[_-]?key|secret|access[_-]?token)\b["']?\s*[:=]\s*["']?[^\s"'{}]{8,}`),
	regexp.MustCompile(`(?i)[?&](key|api_?key|token|access_token|secret)=[^\s&{}]{8,}`), regexp.MustCompile(`://[^/\s:@{}]+:[^/\s@{}]+@`),
}

const named = 6 // the form that needs a digit to count

// Secret finds text that looks like a password or a key.
func Secret(s string) (from, to int) {
	for i, f := range secretForms {
		for _, m := range f.FindAllStringIndex(s, -1) {
			if i == named && !strings.ContainsAny(s[m[0]:m[1]], "0123456789") {
				continue // "the secret: somebody" is a sentence
			}
			return m[0], m[1]
		}
	}
	return -1, -1
}

// Parse reads and checks a file. The sheet is nil when the file cannot be read at all.
func Parse(text string) (*Sheet, []Finding) {
	d, err := yam.Parse(text)
	if err != nil {
		e := err.(*yam.Error)
		return nil, []Finding{{e.Line, e.Col, "error", e.Msg, e.Fix}}
	}
	r := &reader{src: strings.Split(strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n"), "\n")}
	s := &Sheet{Text: text, Doc: d}
	for i, l := range r.src {
		if from, _ := Secret(l); from >= 0 {
			r.say("error", i+1, utf8.RuneCountInString(l[:from])+1, "This looks like a password or a key. A sheet is read by many people and kept for a long time.", "Take it out and make the key invalid if it is real. Keys belong to the model connection.")
		}
	}
	if d.Root.Kind == yam.Empty {
		r.say("error", 1, 1, "The file is empty.", "Begin with sheet: and a name.")
		return s, r.finds
	}
	top := r.part(d.Root, "sheet", "the file")
	s.Name = strings.TrimSpace(r.text(top["sheet"]))
	if utf8.RuneCountInString(s.Name) > 100 || strings.Contains(s.Name, "\n") {
		r.wrong(top["sheet"].Value, "The name is longer than 100 signs or has several lines.", "")
	}
	s.About, s.Model = strings.TrimSpace(r.text(top["about"])), strings.TrimSpace(r.text(top["model"]))
	r.inputs(s, top["inputs"])
	r.limits(s, top["limits"])
	r.agents(s, top["agents"])
	r.tasks(s, top["tasks"])
	s.Result = strings.TrimSpace(r.text(top["result"]))
	r.links(s, top)
	r.tests(s, top["tests"])
	slices.SortStableFunc(r.finds, func(a, b Finding) int { return (a.Line-b.Line)*10000 + a.Col - b.Col })
	return s, r.finds
}

// each calls fn for every entry of a group of named things.
func (r *reader) each(p *yam.Pair, title string, most int, free bool, fn func(*yam.Pair)) {
	if p == nil {
		return
	}
	n := p.Value
	if n.Kind != yam.Map {
		r.wrong(n, fmt.Sprintf("“%s” has to be a group of names.", p.Key), "Write a name and a colon, and the rest below it, two spaces further in.")
		return
	}
	if len(n.Pairs) > most {
		r.wrong(n, fmt.Sprintf("There are %d %s. At most %d are read.", len(n.Pairs), p.Key, most), "")
		return
	}
	low := map[string]string{}
	for _, q := range n.Pairs {
		if !free && (!NameForm.MatchString(q.Key) || utf8.RuneCountInString(q.Key) > 40) {
			r.wrongKey(q, fmt.Sprintf("“%s” cannot be the name of %s.", Short(q.Key, 50), title), nameHelp+" It has at most 40 signs.")
			continue
		}
		if was, twice := low[strings.ToLower(q.Key)]; twice {
			r.wrongKey(q, fmt.Sprintf("“%s” and “%s” differ only in capital letters.", q.Key, was), "Give one of them another name.")
		}
		low[strings.ToLower(q.Key)] = q.Key
		fn(q)
	}
}

func (r *reader) inputs(s *Sheet, p *yam.Pair) {
	r.each(p, "an input", 40, false, func(q *yam.Pair) {
		i := &Input{Name: q.Key, Type: "text", Max: 2000, Line: q.Line}
		s.Inputs = append(s.Inputs, i)
		if q.Value.Kind == yam.Empty {
			return
		}
		f := r.part(q.Value, "input", "the input “"+q.Key+"”")
		i.Type = r.option(f["type"], Keys["input"], "text")
		i.Ask, i.Optional = strings.TrimSpace(r.text(f["ask"])), r.flag(f["optional"])
		i.Choices = vals(r.list(f["choices"]))
		if i.Type == "choice" && len(i.Choices) < 2 {
			r.wrongKey(q, fmt.Sprintf("The choice “%s” needs at least two choices.", q.Key), "Write choices: [one, two].")
		}
		if i.Type != "choice" && f["choices"] != nil {
			r.wrongKey(f["choices"], "Choices belong to the type choice.", "Write type: choice.")
		}
		if i.Type == "number" {
			i.Max = 0
		}
		i.Max = r.num(f["max"], Keys["input"], i.Max)
		if d := f["default"]; d != nil {
			if d.Value.Kind != yam.Text {
				r.wrong(d.Value, "“default” has to be a single value.", "Write "+i.Type+" values in one line, or a list of lines after |.")
				return
			}
			i.HasDefault, i.Default = true, r.typed(d.Value, i.Type)
			if v, err := i.Check(i.Default); err != nil {
				r.wrong(d.Value, fmt.Sprintf("The default does not fit: %s.", err), "")
			} else {
				i.Default = v
			}
		}
	})
}

// typed reads a value that may stand without quotes when its type is a number or a yes-no.
func (r *reader) typed(v *yam.Node, typ string) string {
	switch {
	case typ == "number" && v.Style == 0:
		if v.Raw = signedForm.MatchString(v.Val); !v.Raw && numberForm.MatchString(v.Val) {
			r.wrong(v, fmt.Sprintf("“%s” begins with a zero. Some programs would read another number here.", v.Val), "Leave out the zeros in front, or put quotes around it.")
		}
	case typ == "yes-no" && v.Style == 0 && (v.Val == "true" || v.Val == "false"):
		v.Raw = true
		return map[string]string{"true": "yes", "false": "no"}[v.Val]
	default:
		r.word(v)
	}
	return v.Val
}

// Check reads what somebody filled in.
func (i *Input) Check(v string) (string, error) {
	v = strings.TrimSpace(strings.ReplaceAll(v, "\r\n", "\n"))
	if v == "" {
		if i.Optional {
			return "", nil
		}
		return "", fmt.Errorf("“%s” is missing", i.Name)
	}
	if !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
		return "", fmt.Errorf("“%s” contains signs that are not text", i.Name)
	}
	switch i.Type {
	case "number":
		x, ok := Number(v)
		if !ok {
			return "", fmt.Errorf("“%s” has to be a number such as 12 or 12.5", i.Name)
		}
		if i.Max > 0 {
			if m, _ := Number(fmt.Sprint(i.Max)); x.Cmp(m) > 0 {
				return "", fmt.Errorf("“%s” can be %d at most", i.Name, i.Max)
			}
		}
		return v, nil
	case "date":
		if _, err := time.Parse("2006-01-02", v); err != nil {
			return "", fmt.Errorf("“%s” has to be a date such as 2026-10-31", i.Name)
		}
		return v, nil
	case "yes-no":
		if v != "yes" && v != "no" {
			return "", fmt.Errorf("“%s” has to be yes or no", i.Name)
		}
		return v, nil
	case "choice":
		if !slices.Contains(i.Choices, v) {
			return "", fmt.Errorf("“%s” has to be one of: %s", i.Name, strings.Join(i.Choices, ", "))
		}
		return v, nil
	case "text":
		if strings.ContainsAny(v, "\r\n") {
			return "", fmt.Errorf("“%s” has to fit on one line", i.Name)
		}
	}
	if n := utf8.RuneCountInString(v); int64(n) > i.Max {
		return "", fmt.Errorf("“%s” has %d signs, %d fit", i.Name, n, i.Max)
	}
	return v, nil
}

// Fill checks all inputs of a run and adds the defaults.
func (s *Sheet) Fill(given map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for _, i := range s.Inputs {
		v, has := given[i.Name]
		if (!has || strings.TrimSpace(v) == "") && i.HasDefault {
			v = i.Default
		}
		x, err := i.Check(v)
		if err != nil {
			return nil, err
		}
		out[i.Name] = x
	}
	all := []string{}
	for _, i := range s.Inputs {
		all = append(all, i.Name)
	}
	for k := range given {
		if !slices.Contains(all, k) {
			return nil, fmt.Errorf("this sheet has no input “%s”. %s", Short(k, 40), choose(k, all))
		}
	}
	return out, nil
}

func (r *reader) limits(s *Sheet, p *yam.Pair) {
	s.Limits = Limits{Requests: 50, Minutes: 15, AtOnce: 3, PromptMax: 24000}
	if p == nil {
		return
	}
	s.Limits.Line = p.Line
	f, ks, l := r.part(p.Value, "limits", "the limits"), Keys["limits"], &s.Limits
	if c := f["cost"]; c != nil {
		if v, ok := r.plainNumber(c, decimalForm, "an amount in dollars such as 0.40"); ok {
			l.Cost, l.HasCost = Micros(v), true
			if l.Cost > 1000e6 {
				r.wrong(c.Value, "One run can cost 1,000 dollars at most.", "")
			}
		}
	}
	l.Requests, l.Minutes = r.num(f["requests"], ks, l.Requests), r.num(f["minutes"], ks, l.Minutes)
	l.AtOnce, l.PromptMax = r.num(f["at_once"], ks, l.AtOnce), r.num(f["prompt_bytes"], ks, l.PromptMax)
}

// Micros reads an amount in dollars as millionths.
func Micros(s string) int64 {
	x, ok := Number(s)
	if !ok {
		return 0
	}
	m, _ := Number("1000000")
	x.Mul(x, m)
	n, _ := strconv.ParseInt(x.FloatString(0), 10, 64)
	return n
}

// Dollars writes an amount given in millionths.
func Dollars(n int64) string {
	sign := ""
	if n < 0 {
		sign, n = "-", -n
	}
	s := fmt.Sprintf("%d.%06d", n/1e6, n%1e6)
	for strings.HasSuffix(s, "0") && len(s)-strings.IndexByte(s, '.') > 3 {
		s = s[:len(s)-1]
	}
	return sign + "$" + s
}

func hostOK(h string) bool {
	if len(h) > 200 || !hostForm.MatchString(h) {
		return false
	}
	return true
}

var hostForm = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

func (r *reader) agents(s *Sheet, p *yam.Pair) {
	r.each(p, "an agent", 40, false, func(q *yam.Pair) {
		a := &Agent{Name: q.Key, Line: q.Line, End: max(q.Line, last(q.Value)), Requests: 6, AnswerTokens: 1000}
		s.Agents = append(s.Agents, a)
		f, ks := r.part(q.Value, "agent", "the agent “"+q.Key+"”"), Keys["agent"]
		a.Role, a.Goal, a.Rules = strings.TrimSpace(r.text(f["role"])), strings.TrimSpace(r.text(f["goal"])), strings.TrimSpace(r.text(f["rules"]))
		a.Model = strings.TrimSpace(r.text(f["model"]))
		for _, k := range []string{"role", "goal", "rules"} {
			if x := f[k]; x != nil && strings.Contains(x.Value.Val, "{{") {
				r.wrong(x.Value, "Values in {{ }} belong to a task, not to an agent.", "Move it into do.")
			}
		}
		opens, net := false, false
		for _, t := range r.list(f["tools"]) {
			tool := ToolNamed(t.Val)
			if tool == nil {
				r.wrong(t, fmt.Sprintf("There is no tool “%s”.", Short(t.Val, 40)), choose(t.Val, ToolNames())+" No tool runs commands or code.")
				continue
			}
			a.Tools = append(a.Tools, t.Val)
			opens, net = opens || tool.Papers, net || tool.Net
		}
		for _, x := range r.list(f["reads"]) {
			if !PaperForm.MatchString(x.Val) {
				r.wrong(x, fmt.Sprintf("“%s” cannot be the name of a paper.", Short(x.Val, 60)), "Write a name without folders and with an ending such as .csv, .md or .txt.")
				continue
			}
			a.Reads = append(a.Reads, x.Val)
		}
		for _, x := range r.list(f["hosts"]) {
			if !hostOK(x.Val) {
				r.wrong(x, fmt.Sprintf("“%s” is not the name of a host.", Short(x.Val, 60)), "Write it in small letters and without https://, for example example.org.")
				continue
			}
			a.Hosts = append(a.Hosts, x.Val)
		}
		if opens && len(a.Reads) == 0 {
			r.wrongKey(f["tools"], "Its tools open papers, but it does not say which.", "Add reads: [name.csv].")
		}
		if !opens && f["reads"] != nil {
			r.wrongKey(f["reads"], "No tool of this agent opens papers.", "Add tools: [read_table] or remove reads.")
		}
		if net && len(a.Hosts) == 0 {
			r.wrongKey(f["tools"], "Its tool fetch needs the addresses it may open.", "Add hosts: [example.org].")
		}
		if !net && f["hosts"] != nil {
			r.wrongKey(f["hosts"], "This agent does not have the tool fetch.", "Add it to tools or remove hosts.")
		}
		if f["requests"] != nil && len(a.Tools) == 0 {
			r.hint(f["requests"].Value, "Without tools, an answer takes one request.", "This line has no effect.")
		}
		a.Requests, a.AnswerTokens = r.num(f["requests"], ks, 6), r.num(f["answer_tokens"], ks, 1000)
		if len(a.Tools) == 0 {
			a.Requests = 1
		}
		if t := f["temperature"]; t != nil {
			if v, ok := r.plainNumber(t, decimalForm, "a number from 0 to 2"); ok {
				x, _ := strconv.ParseFloat(v, 64)
				if x > 2 {
					r.wrong(t.Value, "“temperature” has to be between 0 and 2.", "")
				}
				a.Temperature = &x
			}
		}
	})
}

func (r *reader) expect(p *yam.Pair) *Expect {
	if p == nil {
		return nil
	}
	f, ks := r.part(p.Value, "expect", "what is expected"), Keys["expect"]
	e := &Expect{Line: p.Line, As: r.option(f["as"], ks, "text")}
	e.MinWords, e.MaxWords, e.MinLines, e.MaxLines = r.num(f["min_words"], ks, 0), r.num(f["max_words"], ks, 0), r.num(f["min_lines"], ks, 0), r.num(f["max_lines"], ks, 0)
	if e.MaxWords > 0 && e.MinWords > e.MaxWords || e.MaxLines > 0 && e.MinLines > e.MaxLines {
		r.wrongKey(p, "The smallest number is larger than the largest.", "")
	}
	for _, x := range r.list(f["contains"]) {
		e.Contains = append(e.Contains, r.template(x))
	}
	for _, x := range r.list(f["lacks"]) {
		e.Lacks = append(e.Lacks, r.template(x))
	}
	e.NumbersFrom = vals(r.list(f["numbers_from"]))
	e.Holds = r.expr(f["holds"], false)
	if x := f["fields"]; x != nil {
		if e.As != "json" && e.As != "table" {
			r.wrongKey(x, "Fields belong to json or table.", "Write as: json.")
		}
		if x.Value.Kind != yam.Map || len(x.Value.Pairs) == 0 {
			r.wrong(x.Value, "“fields” has to be a group of names with types.", "For example {ship: text, minutes: number}.")
		}
		for _, q := range x.Value.Pairs {
			types := []string{"text", "number", "yes-no", "list"}
			if e.As == "table" {
				types = types[:3]
			}
			if q.Value.Kind != yam.Text || !slices.Contains(types, q.Value.Val) {
				r.wrongKey(q, fmt.Sprintf("The type of “%s” is not known.", Short(q.Key, 40)), choose(q.Value.Val, types))
				continue
			}
			e.Fields = append(e.Fields, Field{q.Key, q.Value.Val})
		}
	}
	return e
}

func (r *reader) tasks(s *Sheet, p *yam.Pair) {
	r.each(p, "a task", 60, false, func(q *yam.Pair) {
		t := &Task{Name: q.Key, Line: q.Line, End: max(q.Line, last(q.Value)), Tries: 1, With: map[string]*Arg{}}
		s.Tasks = append(s.Tasks, t)
		title := "the task “" + q.Key + "”"
		f, ks := r.part(q.Value, "task", title), Keys["task"]
		ways := 0
		for _, k := range []string{"do", "use", "text"} {
			if f[k] != nil {
				ways++
			}
		}
		if ways != 1 {
			r.wrongKey(q, fmt.Sprintf("%s needs exactly one of do, use and text.", "The task “"+q.Key+"”"), "do asks an agent, use runs a tool, text puts a text together.")
		}
		if f["agent"] != nil && f["do"] == nil && ways == 1 {
			r.wrongKey(f["agent"], "An agent needs do.", "Tasks with use or text run without an agent.")
		}
		if f["with"] != nil && f["use"] == nil {
			r.wrongKey(f["with"], "“with” belongs to use.", "")
		}
		switch {
		case f["do"] != nil:
			r.text(f["do"])
			t.Do, t.Agent = r.template(f["do"].Value), strings.TrimSpace(r.text(f["agent"]))
			if f["agent"] == nil {
				r.wrongKey(q, fmt.Sprintf("The task “%s” does not say who does it.", q.Key), "Add agent: and a name.")
			} else if t.Agent != "" && s.Agent(t.Agent) == nil {
				all := []string{}
				for _, a := range s.Agents {
					all = append(all, a.Name)
				}
				r.wrong(f["agent"].Value, fmt.Sprintf("There is no agent “%s”.", Short(t.Agent, 40)), choose(t.Agent, all))
			}
		case f["text"] != nil:
			r.text(f["text"])
			t.Do, t.Plain = r.template(f["text"].Value), true
		case f["use"] != nil:
			t.Use = strings.TrimSpace(r.text(f["use"]))
			r.with(t, f["use"], f["with"], q)
		}
		t.After = vals(r.list(f["after"]))
		t.When = r.expr(f["when"], false)
		if e := f["each"]; e != nil {
			v := strings.TrimSpace(r.text(e))
			ref, ok := parseRef(v)
			if !ok || ref.Scope != "inputs" && (ref.Scope != "tasks" || ref.Field != "result") {
				r.wrong(e.Value, fmt.Sprintf("“%s” is not a list to go through.", Short(v, 60)), "Write tasks.NAME.result or inputs.NAME, without braces.")
			} else {
				ref.Line, ref.Col = e.Value.Line, e.Value.Col
				t.Each = &ref
			}
			if f["most"] == nil {
				r.wrongKey(e, "“each” needs “most”, the largest number of entries.", "For example most: 20.")
			}
		} else if f["most"] != nil {
			r.wrongKey(f["most"], "“most” belongs to each.", "")
		}
		t.Most = r.num(f["most"], ks, 1)
		if x := f["repeat"]; x != nil {
			g := r.part(x.Value, "repeat", "repeat")
			t.Until, t.Rounds = r.expr(g["until"], false), r.num(g["most"], Keys["repeat"], 2)
		}
		t.Expect = r.expect(f["expect"])
		t.Tries, t.Cache = r.num(f["tries"], ks, 1), r.flag(f["cache"])
		if t.Tries > 1 && t.Expect == nil {
			r.wrongKey(f["tries"], "A second try needs “expect”, otherwise every answer passes.", "")
		}
		if f["do"] == nil {
			for _, k := range []string{"tries", "cache", "repeat"} {
				if f[k] != nil {
					r.wrongKey(f[k], fmt.Sprintf("“%s” belongs to tasks of an agent.", k), "Without a model, the same task gives the same result every time.")
				}
			}
		} else if a := s.Agent(t.Agent); t.Cache && a != nil && len(a.Tools) > 0 {
			r.wrongKey(f["cache"], "Answers of an agent with tools are not kept, because what the tools find can change.", "")
		}
		if x := f["save"]; x != nil {
			t.Save = strings.TrimSpace(r.text(x))
			if !PaperForm.MatchString(t.Save) || len(t.Save) > 100 {
				r.wrong(x.Value, fmt.Sprintf("“%s” cannot be the name of a file.", Short(t.Save, 60)), "Write a name without folders and with an ending such as .md, .txt or .csv.")
			}
			for _, o := range s.Tasks[:len(s.Tasks)-1] {
				if t.Save != "" && strings.EqualFold(o.Save, t.Save) {
					r.wrong(x.Value, fmt.Sprintf("The task “%s” saves “%s” as well.", o.Name, t.Save), "")
				}
			}
		}
	})
}

// with reads what a tool is given.
func (r *reader) with(t *Task, use, p, q *yam.Pair) {
	tool := ToolNamed(t.Use)
	if tool == nil {
		if t.Use != "" {
			r.wrong(use.Value, fmt.Sprintf("There is no tool “%s”.", Short(t.Use, 40)), choose(t.Use, ToolNames())+" No tool runs commands or code.")
		}
		return
	}
	f := map[string]*yam.Pair{}
	if p != nil {
		if p.Value.Kind != yam.Map {
			r.wrong(p.Value, "“with” has to be a group of “name: value” lines.", "")
			return
		}
		for _, x := range p.Value.Pairs {
			if !slices.Contains(names(tool.Args), x.Key) {
				r.wrongKey(x, fmt.Sprintf("The tool %s has no “%s”.", tool.Name, Short(x.Key, 40)), choose(x.Key, names(tool.Args)))
				continue
			}
			f[x.Key] = x
		}
	}
	for _, k := range tool.Args {
		x := f[k.Name]
		if x == nil {
			if k.Must {
				r.wrongKey(q, fmt.Sprintf("The tool %s needs “%s”.", tool.Name, k.Name), k.Help)
			}
			continue
		}
		g := &Arg{Key: k}
		kind, _, _ := strings.Cut(k.Type, ":")
		switch kind {
		case "paper":
			v := r.text(x)
			g.Text = Template{{Text: v}}
			if v != "" && !PaperForm.MatchString(v) {
				r.wrong(x.Value, fmt.Sprintf("“%s” cannot be the name of a paper.", Short(v, 60)), "The name has to be written out, without folders and with an ending such as .csv.")
			}
		case "url":
			r.text(x)
			g.Text = r.template(x.Value)
			head := firstText(g.Text)
			u, err := url.Parse(head)
			if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || !hostOK(strings.ToLower(u.Hostname())) || len(g.Text) > 1 && !strings.Contains(strings.TrimPrefix(strings.TrimPrefix(head, "https://"), "http://"), "/") {
				r.wrong(x.Value, "The host of the address has to be written out.", "For example https://example.org/tides?day={{ inputs.day }}.")
			}
		case "template":
			r.text(x)
			g.Text = r.template(x.Value)
		case "text":
			v := r.text(x)
			if strings.Contains(v, "{{") {
				r.wrong(x.Value, fmt.Sprintf("“%s” has to be written out, without {{ }}.", k.Name), "")
			}
			g.Text = Template{{Text: v}}
		case "word":
			g.Text = Template{{Text: r.option(x, tool.Args, "")}}
		case "list":
			g.List = vals(r.list(x))
		case "rows":
			g.Expr = r.expr(x, false)
		case "sum":
			if g.Expr = r.expr(x, true); g.Expr != nil {
				if cs := g.Expr.Columns(); len(cs) > 0 {
					r.wrong(x.Value, fmt.Sprintf("“%s” is not a number.", cs[0]), "Values begin with inputs. or tasks., for example tasks.total.result.")
				}
			}
		case "number":
			g.Num = r.num(x, tool.Args, 0)
		}
		t.With[k.Name] = g
	}
	if t.Use == "total" && t.With["column"] == nil && t.With["how"] != nil && lit(t.With["how"].Text) != "count" {
		r.wrongKey(q, "The tool total needs “column”.", "Only count works without one.")
	}
}

// links checks everything that refers to something else.
func (r *reader) links(s *Sheet, top map[string]*yam.Pair) {
	inputs, tasks := []string{}, []string{}
	for _, i := range s.Inputs {
		inputs = append(inputs, i.Name)
	}
	for _, t := range s.Tasks {
		tasks = append(tasks, t.Name)
	}
	used, asks := map[string]bool{}, false
	for _, t := range s.Tasks {
		dep := func(n string) {
			if !slices.Contains(t.Deps, n) {
				t.Deps = append(t.Deps, n)
			}
		}
		check := func(refs []Ref, line, col int, inside string) {
			for _, f := range refs {
				l, c := f.Line, f.Col
				if l == 0 {
					l, c = line, col
				}
				switch f.Scope {
				case "inputs":
					used[f.Name] = true
					if !slices.Contains(inputs, f.Name) {
						fix := choose(f.Name, inputs)
						if len(inputs) == 0 {
							fix = "Add it under inputs:."
						} else if strings.Contains(f.Name, "-") {
							fix += " For a subtraction, put spaces around the minus."
						}
						r.say("error", l, c, fmt.Sprintf("There is no input “%s”.", f.Name), fix)
					}
				case "tasks":
					if f.Name == t.Name {
						r.say("error", l, c, "A task cannot use its own result.", "For several rounds there is repeat, with last for the round before.")
					} else if !slices.Contains(tasks, f.Name) {
						r.say("error", l, c, fmt.Sprintf("There is no task “%s”.", f.Name), choose(f.Name, tasks))
					} else {
						dep(f.Name)
					}
				case "item":
					if t.Each == nil {
						r.say("error", l, c, "item is only known in a task with each.", "")
					}
				case "last":
					if t.Rounds == 0 {
						r.say("error", l, c, "last is only known in a task with repeat.", "")
					}
				case "result", "count":
					if inside != "after" {
						r.say("error", l, c, fmt.Sprintf("%s is only known in expect and until.", f.Scope), "Write tasks.NAME."+f.Scope+" for another task, or ["+f.Scope+"] for a column with this name.")
					}
				}
			}
		}
		noCols := func(e *Expr) {
			if cs := e.Columns(); len(cs) > 0 {
				r.say("error", e.Line, e.Col, fmt.Sprintf("“%s” is not known here.", cs[0]), "Put quotes around a word, or write inputs., tasks. or item. in front of a name.")
			}
		}
		check(t.Do.Refs(), t.Line, 1, "")
		for _, k := range slices.Sorted(mapKeys(t.With)) {
			g := t.With[k]
			check(g.Text.Refs(), t.Line, 1, "")
			if g.Expr != nil {
				check(g.Expr.Refs(), g.Expr.Line, g.Expr.Col, "")
			}
		}
		if t.When != nil {
			check(t.When.Refs(), t.When.Line, t.When.Col, "")
			noCols(t.When)
			for _, f := range t.When.Refs() {
				if f.Scope == "item" || f.Scope == "last" {
					r.say("error", t.When.Line, t.When.Col, "when is decided once, before the first entry and the first round.", "")
				}
			}
		}
		if t.Until != nil {
			check(t.Until.Refs(), t.Until.Line, t.Until.Col, "after")
			noCols(t.Until)
		}
		if t.Each != nil {
			check([]Ref{*t.Each}, t.Line, 1, "")
			for _, i := range s.Inputs {
				if t.Each.Scope == "inputs" && i.Name == t.Each.Name && i.Type != "lines" {
					r.say("error", t.Each.Line, t.Each.Col, fmt.Sprintf("The input “%s” is not a list.", i.Name), "Give it type: lines.")
				}
			}
		}
		if e := t.Expect; e != nil {
			for _, x := range append(slices.Clone(e.Contains), e.Lacks...) {
				check(x.Refs(), e.Line, 1, "")
			}
			if e.Holds != nil {
				check(e.Holds.Refs(), e.Holds.Line, e.Holds.Col, "after")
				noCols(e.Holds)
			}
			for _, n := range e.NumbersFrom {
				if n == "inputs" {
					continue
				}
				check([]Ref{{Scope: "tasks", Name: n, Field: "result", Line: e.Line, Col: 1}}, 0, 0, "")
			}
		}
		for _, n := range t.After {
			if n == t.Name || !slices.Contains(tasks, n) {
				r.say("error", t.Line, 1, fmt.Sprintf("“%s” cannot wait for “%s”.", t.Name, Short(n, 40)), choose(n, slices.DeleteFunc(slices.Clone(tasks), func(x string) bool { return x == t.Name })))
				continue
			}
			dep(n)
		}
		slices.Sort(t.Deps)
		asks = asks || t.Agent != ""
	}
	if c := s.cycle(); len(c) > 0 {
		r.say("error", s.Task(c[0]).Line, 1, "These tasks wait for each other: "+strings.Join(c, " → ")+".", "One of them has to begin without the others.")
	}
	if s.Result == "" && len(s.Tasks) > 0 {
		s.Result = s.Tasks[len(s.Tasks)-1].Name
	} else if p := top["result"]; p != nil && s.Result != "" && s.Task(s.Result) == nil {
		r.wrong(p.Value, fmt.Sprintf("There is no task “%s”.", Short(s.Result, 40)), choose(s.Result, tasks))
	}
	if asks && !s.Limits.HasCost {
		line, col := 1, 1
		if s.Limits.Line > 0 {
			line = s.Limits.Line
		}
		r.say("error", line, col, "This sheet asks a model but does not say what a run may cost.", "Add limits: and below it cost: 0.50 for fifty cents.")
	}
	for _, a := range s.Agents {
		if !slices.ContainsFunc(s.Tasks, func(t *Task) bool { return t.Agent == a.Name }) {
			r.say("hint", a.Line, 1, fmt.Sprintf("The agent “%s” has no task.", a.Name), "")
		}
	}
	for _, i := range s.Inputs {
		if !used[i.Name] {
			r.say("hint", i.Line, 1, fmt.Sprintf("The input “%s” is not used.", i.Name), "")
		}
	}
}

func mapKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// cycle finds tasks that wait for each other.
func (s *Sheet) cycle() []string {
	state, way := map[string]int{}, []string{}
	var walk func(string) []string
	walk = func(n string) []string {
		state[n] = 1
		way = append(way, n)
		if t := s.Task(n); t != nil {
			for _, d := range t.Deps {
				if state[d] == 1 {
					return append(slices.Clone(way[slices.Index(way, d):]), d)
				}
				if state[d] == 0 {
					if c := walk(d); c != nil {
						return c
					}
				}
			}
		}
		state[n], way = 2, way[:len(way)-1]
		return nil
	}
	for _, t := range s.Tasks {
		if state[t.Name] == 0 {
			if c := walk(t.Name); c != nil {
				return c
			}
		}
	}
	return nil
}

func (r *reader) tests(s *Sheet, p *yam.Pair) {
	r.each(p, "a test", 100, true, func(q *yam.Pair) {
		t := &Test{Name: q.Key, Line: q.Line, Inputs: map[string]string{}, Papers: map[string]string{}, Pages: map[string]string{}, Answers: map[string][]string{}}
		s.Tests = append(s.Tests, t)
		f := r.part(q.Value, "test", "the test “"+Short(q.Key, 40)+"”")
		texts := func(p *yam.Pair, into map[string]string, ok func(*yam.Pair) bool) {
			if p == nil {
				return
			}
			if p.Value.Kind != yam.Map {
				r.wrong(p.Value, fmt.Sprintf("“%s” has to be a group of “name: value” lines.", p.Key), "")
				return
			}
			for _, x := range p.Value.Pairs {
				if x.Value.Kind > yam.Text {
					r.wrong(x.Value, "A text was expected here.", "For several lines, put a | after the colon.")
				} else if ok(x) {
					into[x.Key] = x.Value.Val
				}
			}
		}
		texts(f["inputs"], t.Inputs, func(x *yam.Pair) bool {
			for _, i := range s.Inputs {
				if i.Name == x.Key {
					x.Value.Val, x.Value.Raw = r.typedTest(x.Value, i.Type)
					if _, err := i.Check(yesNo(x.Value, i.Type)); err != nil {
						r.wrong(x.Value, "This does not fit: "+err.Error()+".", "")
					}
					t.Inputs[x.Key] = yesNo(x.Value, i.Type)
					return false
				}
			}
			all := []string{}
			for _, i := range s.Inputs {
				all = append(all, i.Name)
			}
			r.wrongKey(x, fmt.Sprintf("There is no input “%s”.", Short(x.Key, 40)), choose(x.Key, all))
			return false
		})
		texts(f["papers"], t.Papers, func(x *yam.Pair) bool {
			if !slices.Contains(s.Papers(), x.Key) {
				r.wrongKey(x, fmt.Sprintf("No task opens the paper “%s”.", Short(x.Key, 60)), choose(x.Key, s.Papers()))
			}
			return true
		})
		texts(f["pages"], t.Pages, func(x *yam.Pair) bool { return true })
		if a := f["answers"]; a != nil {
			if a.Value.Kind != yam.Map {
				r.wrong(a.Value, "“answers” has to be a group of tasks.", "")
			}
			for _, x := range a.Value.Pairs {
				if k := s.Task(x.Key); k == nil || k.Agent == "" {
					r.wrongKey(x, fmt.Sprintf("“%s” is not a task of an agent.", Short(x.Key, 40)), "")
					continue
				}
				list := []*yam.Node{x.Value}
				if x.Value.Kind == yam.List {
					list = nil
					for _, i := range x.Value.Items {
						list = append(list, i.Value)
					}
				}
				for _, n := range list {
					if n.Kind != yam.Text {
						r.wrong(n, "An answer has to be a text.", "For the use of a tool write 'use: calculate {\"expression\": \"1 + 1\"}'.")
						continue
					}
					r.word(n)
					t.Answers[x.Key] = append(t.Answers[x.Key], n.Val)
				}
			}
		}
		if f["expect"] == nil {
			return
		}
		r.each(f["expect"], "a task", 60, false, func(x *yam.Pair) {
			if s.Task(x.Key) == nil {
				all := []string{}
				for _, k := range s.Tasks {
					all = append(all, k.Name)
				}
				r.wrongKey(x, fmt.Sprintf("There is no task “%s”.", x.Key), choose(x.Key, all))
				return
			}
			g := r.part(x.Value, "outcome", "what is expected of “"+x.Key+"”")
			o := Outcome{Task: x.Key, Line: x.Line, Contains: vals(r.list(g["contains"])), Lacks: vals(r.list(g["lacks"]))}
			if g["skipped"] != nil {
				b := r.flag(g["skipped"])
				o.Skipped = &b
			}
			if g["failed"] != nil {
				b := r.flag(g["failed"])
				o.Failed = &b
			}
			if g["requests"] != nil {
				n := r.num(g["requests"], Keys["outcome"], 0)
				o.Requests = &n
			}
			if g["equals"] != nil {
				v := r.text(g["equals"])
				o.Equals = &v
			}
			t.Expect = append(t.Expect, o)
		})
	})
}

func (r *reader) typedTest(v *yam.Node, typ string) (string, bool) {
	r.typed(v, typ)
	return v.Val, v.Raw
}

func yesNo(v *yam.Node, typ string) string {
	if typ == "yes-no" && v.Raw {
		return map[string]string{"true": "yes", "false": "no"}[v.Val]
	}
	return v.Val
}

// Format brings a file into its one form. It refuses files with errors.
func Format(text string) (string, []Finding) {
	s, fs := Parse(text)
	if s == nil || Failed(fs) {
		return "", fs
	}
	return yam.Format(s.Doc), fs
}

// FileName proposes a name for the file of a sheet.
func FileName(name string) string {
	out := strings.Map(func(r rune) rune {
		if NameForm.MatchString("a" + string(r)) {
			return r
		}
		return '-'
	}, strings.ToLower(strings.TrimSpace(name)))
	out = strings.Trim(regexp.MustCompile(`-+`).ReplaceAllString(out, "-"), "-")
	if out == "" {
		out = "sheet"
	}
	r := []rune(out)
	return path.Base(string(r[:min(60, len(r))])) + ".yaml"
}
