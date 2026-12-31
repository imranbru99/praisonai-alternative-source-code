package crew

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/praisonai-alternative-source-code/internal/sheet"
)

// Step is one line of the journal.
type Step struct {
	ID        int64    `json:"id"`
	Task      string   `json:"task"`
	Item      int      `json:"item"`  // 1 for the first entry of each, 0 without each
	Round     int      `json:"round"` // of repeat
	Try       int      `json:"try"`
	Seq       int      `json:"seq"` // position inside of a try
	Line      int      `json:"line"`
	Kind      string   `json:"kind"` // request, tool, check, unit, task
	Name      string   `json:"name,omitempty"`
	Status    string   `json:"status"` // asked, done, refused, unsure, lost, old, failed, skipped
	Hash      string   `json:"hash,omitempty"`
	In        string   `json:"in,omitempty"`
	Out       string   `json:"out,omitempty"`
	Why       []string `json:"why,omitempty"`
	Table     bool     `json:"table,omitempty"`
	Cached    bool     `json:"cached,omitempty"`
	TokensIn  int64    `json:"tokens_in,omitempty"`
	TokensOut int64    `json:"tokens_out,omitempty"`
	Cost      int64    `json:"cost,omitempty"` // paid, or held while the outcome is open
	Began     int64    `json:"began"`          // milliseconds
	Ended     int64    `json:"ended,omitempty"`
}

// Env is everything a run needs from outside.
type Env struct {
	Model func(name string) (Spec, error)
	Ask   func(ctx context.Context, model string, body []byte) (Reply, error)
	Paper func(name string) (string, error)
	Fetch func(ctx context.Context, address string, hosts []string) (string, error)
	Save  func(*Step) error                                     // adds a step when its ID is 0, otherwise changes it
	Take  func(most int64) (settle func(paid int64), err error) // sets money aside before a request and settles it afterwards
	Kept  func(hash string) (Reply, bool)                       // earlier answers
	Keep  func(hash string, r Reply)                            //
	Stop  func() bool                                           // asked between steps
	Now   func() time.Time                                      //
	Pause time.Duration                                         // before a refused request is repeated
	Step  func(task string, item, round, try int)               // told before each request
}

// Run is one run of a sheet.
type Run struct {
	Sheet  *sheet.Sheet
	Inputs map[string]string
	Date   string // the day the run began
	Past   []*Step
	Env    Env

	mu       sync.Mutex
	results  map[string]*result
	spent    int64
	requests int64
	sem      chan struct{}
	began    time.Time
	halt     bool
}

type result struct {
	text  string
	n     int64
	table bool
	skip  bool
}

// Outcome is how a run ended.
type Outcome struct {
	Status string // done, failed, stopped, unsure
	Result string
	Table  bool
	Task   string // where it failed
	Line   int
	Error  string
	Files  map[string]string
	Cost   int64
	Asked  int64
}

type halted struct{ status, msg string }

func (h *halted) Error() string { return h.msg }

func stopWith(status, f string, a ...any) error { return &halted{status, fmt.Sprintf(f, a...)} }

// Do works through the sheet. Finished steps of Past are not repeated.
func (r *Run) Do(ctx context.Context) Outcome {
	r.results = map[string]*result{}
	r.sem = make(chan struct{}, r.Sheet.Limits.AtOnce)
	if r.Env.Now == nil {
		r.Env.Now = time.Now
	}
	r.began = time.Now()
	for _, s := range r.Past {
		if s.Kind == "request" && !s.Cached && s.Status != "refused" {
			r.spent += s.Cost
			r.requests++
		}
	}
	for _, s := range r.Past {
		if s.Kind == "request" && s.Status == "asked" {
			// the program ended while this request was out
			s.Status, s.Why = "unsure", []string{"The program ended before the answer arrived. It is not known whether the service worked on it."}
			s.Ended = r.ms()
			if err := r.save(s); err != nil {
				return r.end(nil, err)
			}
		}
	}
	whole := map[string]bool{}
	for _, s := range r.Past {
		if s.Kind == "unit" && s.Status == "done" {
			whole[fmt.Sprint(s.Task, "/", s.Item)] = true
		}
	}
	for _, s := range r.Past {
		// what is worked out again without cost gets a new line in the journal
		again := s.Kind == "check" || s.Kind == "tool" && s.Round == 0 || s.Kind == "task" && s.Status == "failed"
		if again && s.Status != "old" && !whole[fmt.Sprint(s.Task, "/", s.Item)] {
			s.Status = "old"
			if err := r.save(s); err != nil {
				return r.end(nil, err)
			}
		}
	}
	for _, s := range r.Past {
		if s.Kind == "request" && s.Status == "unsure" {
			return r.end(r.Sheet.Task(s.Task), stopWith("unsure", "A request was on its way when the connection or the program ended."))
		}
		if s.Kind == "task" && (s.Status == "done" || s.Status == "skipped") {
			r.results[s.Task] = &result{s.Out, count(s.Out, s.Table), s.Table, s.Status == "skipped"}
		}
	}
	type back struct {
		t   *sheet.Task
		err error
	}
	ch, out, going := make(chan back), 0, map[string]bool{}
	var first back
	for {
		if first.err == nil {
			for _, t := range r.Sheet.Tasks {
				if r.sem != nil && cap(r.sem) == 1 && out > 0 {
					break // one after the other, in a fixed order
				}
				if going[t.Name] || r.result(t.Name) != nil || !r.ready(t) {
					continue
				}
				going[t.Name] = true
				out++
				go func() { ch <- back{t, r.task(ctx, t)} }()
			}
		}
		if out == 0 {
			break
		}
		b := <-ch
		out--
		if b.err != nil {
			// an open request matters more than a failure beside it
			var h, was *halted
			if first.err == nil || errors.As(b.err, &h) && h.status == "unsure" && (!errors.As(first.err, &was) || was.status != "unsure") {
				first = b
			}
			r.mu.Lock()
			r.halt = true
			r.mu.Unlock()
		}
	}
	return r.end(first.t, first.err)
}

func (r *Run) end(t *sheet.Task, err error) Outcome {
	o := Outcome{Status: "done", Files: map[string]string{}, Cost: r.spent, Asked: r.requests}
	if err != nil {
		o.Status, o.Error = "failed", err.Error()
		var h *halted
		if errors.As(err, &h) {
			o.Status = h.status
		}
		if t != nil {
			o.Task, o.Line = t.Name, t.Line
		}
	}
	for _, t := range r.Sheet.Tasks {
		if x := r.results[t.Name]; x != nil && !x.skip && t.Save != "" {
			o.Files[t.Save] = x.text
		}
	}
	if x := r.results[r.Sheet.Result]; x != nil && err == nil {
		o.Result, o.Table = x.text, x.table
	}
	return o
}

func (r *Run) ms() int64 { return r.Env.Now().UnixMilli() }

func (r *Run) save(s *Step) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Env.Save == nil {
		return nil
	}
	if err := r.Env.Save(s); err != nil {
		return fmt.Errorf("the journal could not be written: %w", err)
	}
	return nil
}

func (r *Run) result(n string) *result {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.results[n]
}

func (r *Run) ready(t *sheet.Task) bool {
	for _, d := range t.Deps {
		if r.result(d) == nil {
			return false
		}
	}
	return true
}

// next asks whether the next step may begin.
func (r *Run) next(ctx context.Context) error {
	if r.Env.Stop != nil && r.Env.Stop() || ctx.Err() != nil {
		return stopWith("stopped", "The run was stopped.")
	}
	r.mu.Lock()
	h := r.halt
	r.mu.Unlock()
	if h {
		return stopWith("stopped", "Another task ended the run.")
	}
	if time.Since(r.began) > time.Duration(r.Sheet.Limits.Minutes)*time.Minute {
		return stopWith("failed", "The run took longer than the %d minutes the sheet allows.", r.Sheet.Limits.Minutes)
	}
	return nil
}

type entry struct {
	text string
	row  map[string]string
}

// values answers references for one entry and one round.
func (r *Run) values(it *entry, last string) sheet.Values {
	return func(f sheet.Ref) (string, bool) {
		switch f.Scope {
		case "inputs":
			v, ok := r.Inputs[f.Name]
			return v, ok
		case "all inputs":
			all := []string{}
			for _, i := range r.Sheet.Inputs {
				all = append(all, r.Inputs[i.Name])
			}
			return strings.Join(all, "\n"), true
		case "tasks":
			x := r.result(f.Name)
			if x == nil {
				return "", false
			}
			if f.Field == "count" {
				return fmt.Sprint(x.n), true
			}
			return x.text, true
		case "item":
			if it == nil {
				return "", false
			}
			if f.Field == "" {
				return it.text, true
			}
			v, ok := it.row[f.Field]
			return v, ok
		case "last":
			return last, true
		case "run":
			return r.Date, true
		}
		return "", false
	}
}

func (r *Run) entries(t *sheet.Task) ([]*entry, error) {
	text, table := "", false
	if t.Each.Scope == "inputs" {
		text = r.Inputs[t.Each.Name]
	} else if x := r.result(t.Each.Name); x != nil {
		text, table = x.text, x.table
	}
	out := []*entry{}
	if table {
		if strings.TrimSpace(text) == "" {
			return out, nil
		}
		tb, err := sheet.ReadTable(text)
		if err != nil {
			return nil, err
		}
		for _, row := range tb.Rows {
			e, say := &entry{row: map[string]string{}}, []string{}
			for i, c := range tb.Cols {
				e.row[c] = row[i]
				say = append(say, c+": "+row[i])
			}
			e.text = strings.Join(say, "; ")
			out = append(out, e)
		}
	} else {
		for _, l := range strings.Split(text, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				out = append(out, &entry{text: l})
			}
		}
	}
	if int64(len(out)) > t.Most {
		return nil, fmt.Errorf("%s has %d entries, the sheet allows %d. Nothing was begun", t.Each, len(out), t.Most)
	}
	return out, nil
}

func (r *Run) task(ctx context.Context, t *sheet.Task) error {
	if err := r.next(ctx); err != nil {
		return err
	}
	whole := &Step{Task: t.Name, Line: t.Line, Kind: "task", Began: r.ms()}
	finish := func(x *result) error {
		whole.Out, whole.Table, whole.Ended = x.text, x.table, r.ms()
		whole.Status = "done"
		if x.skip {
			whole.Status, whole.Why = "skipped", []string{"“" + sheet.Short(t.When.Src, 120) + "” is not true."}
		}
		if err := r.save(whole); err != nil {
			return err
		}
		r.mu.Lock()
		r.results[t.Name] = x
		r.mu.Unlock()
		return nil
	}
	fail := func(err error) error {
		var h *halted
		if errors.As(err, &h) && h.status != "failed" {
			return err
		}
		whole.Status, whole.Why, whole.Ended = "failed", []string{err.Error()}, r.ms()
		if e := r.save(whole); e != nil {
			return e
		}
		return err
	}
	if t.When != nil {
		ok, err := t.When.True(r.values(nil, ""))
		if err != nil {
			return fail(fmt.Errorf("the condition of “%s” cannot be worked out: %w", t.Name, err))
		}
		if !ok {
			return finish(&result{skip: true})
		}
	}
	if t.Each == nil {
		x, err := r.limited(ctx, t, nil, 0)
		if err != nil {
			return fail(err)
		}
		return finish(x)
	}
	es, err := r.entries(t)
	if err != nil {
		return fail(err)
	}
	got, errs := make([]*result, len(es)), make([]error, len(es))
	if cap(r.sem) == 1 {
		for i, e := range es {
			if got[i], errs[i] = r.limited(ctx, t, e, i+1); errs[i] != nil {
				break
			}
		}
	} else {
		var wg sync.WaitGroup
		for i, e := range es {
			wg.Go(func() {
				if got[i], errs[i] = r.limited(ctx, t, e, i+1); errs[i] != nil {
					r.mu.Lock()
					r.halt = true
					r.mu.Unlock()
				}
			})
		}
		wg.Wait()
	}
	var worst error
	for i, e := range errs {
		if e == nil {
			continue
		}
		var h *halted
		stop := errors.As(e, &h) && h.status == "stopped"
		if !stop && !errors.As(e, &h) {
			e = fmt.Errorf("entry %d (%s): %w", i+1, sheet.Short(es[i].text, 40), e)
		}
		if h != nil && h.status == "unsure" {
			worst = e
			break
		}
		if worst == nil || !stop {
			var w *halted
			if worst == nil || errors.As(worst, &w) && w.status == "stopped" {
				worst = e
			}
		}
	}
	if worst != nil {
		return fail(worst)
	}
	x, err := gather(got)
	if err != nil {
		return fail(err)
	}
	return finish(x)
}

// gather puts the results of all entries together.
func gather(got []*result) (*result, error) {
	out := &result{}
	if len(got) == 0 {
		return out, nil
	}
	tables, lines := true, true
	for _, g := range got {
		tables, lines = tables && g.table, lines && !strings.Contains(g.text, "\n")
	}
	if tables {
		var all *sheet.Table
		for i, g := range got {
			t, err := sheet.ReadTable(g.text)
			if err != nil {
				return nil, err
			}
			if all == nil {
				all = t
				continue
			}
			if !slices.Equal(all.Cols, t.Cols) {
				return nil, fmt.Errorf("the table of entry %d has other columns than the first one", i+1)
			}
			all.Rows = append(all.Rows, t.Rows...)
		}
		out.text, out.table, out.n = all.String(), true, int64(len(all.Rows))
		return out, nil
	}
	sep := "\n\n"
	if lines {
		sep = "\n"
	}
	parts := []string{}
	for _, g := range got {
		if strings.TrimSpace(g.text) != "" {
			parts = append(parts, g.text)
		}
	}
	out.text = strings.Join(parts, sep)
	out.n = count(out.text, false)
	return out, nil
}

func (r *Run) limited(ctx context.Context, t *sheet.Task, e *entry, item int) (*result, error) {
	for _, s := range r.Past {
		if s.Kind == "unit" && s.Task == t.Name && s.Item == item && s.Status == "done" {
			return &result{s.Out, count(s.Out, s.Table), s.Table, false}, nil
		}
	}
	r.sem <- struct{}{}
	defer func() { <-r.sem }()
	return r.unit(ctx, t, e, item)
}

// unit does a task for one entry.
func (r *Run) unit(ctx context.Context, t *sheet.Task, e *entry, item int) (*result, error) {
	began, last := r.ms(), ""
	var x *result
	why := []string{}
	for round := 1; ; round++ {
		if err := r.next(ctx); err != nil {
			return nil, err
		}
		var err error
		v := r.values(e, last)
		if t.Agent != "" {
			x, err = r.work(ctx, t, v, item, round)
		} else {
			x, err = r.plain(ctx, t, v, item)
		}
		if err != nil {
			return nil, err
		}
		if len(x.text) > maxResult {
			return nil, fmt.Errorf("the result of “%s” is larger than %d kB", t.Name, maxResult>>10)
		}
		if t.Rounds == 0 {
			break
		}
		ok, err := t.Until.True(func(f sheet.Ref) (string, bool) {
			switch f.Scope {
			case "result":
				return x.text, true
			case "count":
				return fmt.Sprint(x.n), true
			}
			return v(f)
		})
		if err != nil {
			return nil, fmt.Errorf("“until” of “%s” cannot be worked out: %w", t.Name, err)
		}
		if ok {
			why = append(why, fmt.Sprintf("Good enough after round %d.", round))
			break
		}
		if int64(round) == t.Rounds {
			why = append(why, fmt.Sprintf("After %d rounds “%s” is still not true. The last result is used.", round, sheet.Short(t.Until.Src, 80)))
			break
		}
		last = x.text
	}
	s := &Step{Task: t.Name, Item: item, Line: t.Line, Kind: "unit", Name: say(e), Status: "done", Out: x.text, Table: x.table, Why: why, Began: began, Ended: r.ms()}
	return x, r.save(s)
}

func say(e *entry) string {
	if e == nil {
		return ""
	}
	return sheet.Short(e.text, 120)
}

// plain does a task without a model.
func (r *Run) plain(ctx context.Context, t *sheet.Task, v sheet.Values, item int) (*result, error) {
	s := &Step{Task: t.Name, Item: item, Line: t.Line, Kind: "tool", Name: t.Use, Began: r.ms()}
	x := &result{}
	var err error
	if t.Plain {
		s.Name = "text"
		x.text, err = t.Do.Fill(v)
		x.text = strings.TrimSpace(x.text)
	} else {
		var j job
		if j, err = given(t, v); err == nil {
			s.In = j.String()
			x.text, x.table, err = r.use(ctx, j, r.Sheet.Papers(), r.Sheet.HostsOf(t))
		}
	}
	if err == nil && t.Expect != nil {
		if x.table = x.table || t.Expect.As == "table"; !t.Plain || t.Expect.As != "text" {
			x.text = tidy(t.Expect, x.text)
		}
		if f := faults(t.Expect, x.text, v); len(f) > 0 {
			s.Why = f
			err = errors.New("the result does not fit: " + strings.Join(f, " "))
		}
	}
	x.n = count(x.text, x.table)
	s.Status, s.Out, s.Table, s.Ended = "done", x.text, x.table, r.ms()
	if err != nil {
		s.Status = "failed"
		if len(s.Why) == 0 {
			s.Why = []string{err.Error()}
		}
	}
	if e := r.save(s); e != nil {
		return nil, e
	}
	return x, err
}

func (j job) String() string {
	out := []string{}
	add := func(k, v string) {
		if v != "" {
			out = append(out, k+": "+v)
		}
	}
	add("paper", j.paper)
	add("url", j.url)
	if j.expr != nil {
		add("expression", j.expr.Src)
	}
	add("column", j.column)
	add("how", j.how)
	add("by", j.by)
	add("columns", strings.Join(j.view.Columns, ", "))
	if j.view.Where != nil {
		add("where", j.view.Where.Src)
	}
	add("sort", j.view.Sort)
	if j.view.Limit > 0 {
		add("limit", fmt.Sprint(j.view.Limit))
	}
	if j.table != "" {
		add("table", fmt.Sprintf("%d lines", strings.Count(j.table, "\n")+1))
	}
	return strings.Join(out, "\n")
}

// material puts values into an assignment. Foreign text gets marks, plain numbers do not.
func material(s *sheet.Sheet, v sheet.Values) sheet.Values {
	return func(f sheet.Ref) (string, bool) {
		x, ok := v(f)
		if !ok {
			return x, ok
		}
		if _, num := sheet.Number(x); num || f.Scope == "run" || f.Field == "count" && f.Scope == "tasks" {
			return x, true
		}
		if f.Scope == "inputs" {
			for _, i := range s.Inputs {
				if i.Name == f.Name && (i.Type == "date" || i.Type == "yes-no" || i.Type == "choice") {
					return x, true
				}
			}
		}
		n := f.Name
		if n == "" {
			n = f.String()
		}
		return fence(n, x), true
	}
}

// work lets an agent do a task: it asks, uses tools, checks and asks again.
func (r *Run) work(ctx context.Context, t *sheet.Task, v sheet.Values, item, round int) (*result, error) {
	a := r.Sheet.Agent(t.Agent)
	do, err := t.Do.Fill(material(r.Sheet, v))
	if err != nil {
		return nil, err
	}
	used := []*Step{}
	msgs := []message{{Role: "system", Content: system(a, t)}, {Role: "user", Content: do}}
	for try := 1; ; try++ {
		text, cut, steps, err := r.talk(ctx, t, a, &msgs, item, round, try)
		used = append(used, steps...)
		if err != nil {
			return nil, err
		}
		text = tidy(t.Expect, text)
		bad := faults(t.Expect, text, v)
		if cut {
			bad = append([]string{fmt.Sprintf("The answer broke off at %d tokens, the most that answer_tokens allows.", a.AnswerTokens)}, bad...)
		}
		if t.Expect != nil || cut || len(bad) > 0 {
			c := &Step{Task: t.Name, Item: item, Round: round, Try: try, Seq: 99, Line: t.Line, Kind: "check", Status: "done", Out: text, Why: bad, Began: r.ms(), Ended: r.ms()}
			if len(bad) > 0 {
				c.Status = "failed"
			}
			if err := r.save(c); err != nil {
				return nil, err
			}
		}
		if len(bad) == 0 {
			tb := t.Expect != nil && t.Expect.As == "table"
			return &result{text, count(text, tb), tb, false}, nil
		}
		if int64(try) >= t.Tries {
			// when somebody goes on later, these answers are not taken again
			for _, s := range used {
				r.mu.Lock()
				s.Status = "old"
				r.mu.Unlock()
				if err := r.save(s); err != nil {
					return nil, err
				}
			}
			n := "The answer does"
			if try > 1 {
				n = fmt.Sprintf("After %d tries the answer still does", try)
			}
			return nil, fmt.Errorf("%s not fit: %s", n, strings.Join(bad, " "))
		}
		msgs = append(msgs, message{Role: "assistant", Content: text}, message{Role: "user", Content: "This does not fit yet:\n- " + strings.Join(bad, "\n- ") + "\nAnswer again, complete and corrected."})
	}
}

// talk asks until there is a text. In between, the agent may use its tools.
func (r *Run) talk(ctx context.Context, t *sheet.Task, a *sheet.Agent, msgs *[]message, item, round, try int) (string, bool, []*Step, error) {
	steps := []*Step{}
	for n := int64(1); ; n++ {
		tools := len(a.Tools) > 0 && n < a.Requests
		if len(a.Tools) > 0 && !tools {
			*msgs = append(*msgs, message{Role: "user", Content: "Give your answer now, without any more tools."})
		}
		p, s, err := r.request(ctx, t, a, *msgs, tools, item, round, try, int(n)*10)
		if s != nil {
			steps = append(steps, s)
		}
		if err != nil {
			return "", false, steps, err
		}
		if len(p.Calls) == 0 || !tools {
			return p.Text, p.Cut, steps, nil
		}
		*msgs = append(*msgs, message{Role: "assistant", Content: p.Text, Calls: p.Calls})
		for i, c := range p.Calls {
			out, s, err := r.tool(ctx, t, a, c, item, round, try, int(n)*10+i+1)
			if s != nil {
				steps = append(steps, s)
			}
			if err != nil {
				return "", false, steps, err
			}
			*msgs = append(*msgs, message{Role: "tool", CallID: c.ID, Content: out})
		}
	}
}

func (r *Run) tool(ctx context.Context, t *sheet.Task, a *sheet.Agent, c call, item, round, try, seq int) (string, *Step, error) {
	h := hash(c.Function.Name + "\x00" + c.Function.Args)
	if s := r.earlier("tool", t.Name, item, round, try, seq, h); s != nil {
		return s.told(), s, nil
	}
	if err := r.next(ctx); err != nil {
		return "", nil, err
	}
	s := &Step{Task: t.Name, Item: item, Round: round, Try: try, Seq: seq, Line: t.Line, Kind: "tool", Name: sheet.Short(c.Function.Name, 40), Hash: h, In: sheet.Short(c.Function.Args, 4000), Began: r.ms(), Status: "done"}
	var err error
	if !slices.Contains(a.Tools, c.Function.Name) {
		err = errors.New("this agent does not have this tool")
	} else {
		var j job
		if j, err = asked(c.Function.Name, c.Function.Args); err == nil {
			s.Out, s.Table, err = r.use(ctx, j, a.Reads, a.Hosts)
		}
	}
	if len(s.Out) > 8000 {
		k := 8000
		for k > 0 && s.Out[k]&0xc0 == 0x80 {
			k--
		}
		s.Why = []string{fmt.Sprintf("Only the first %d of %d bytes were given to the model.", k, len(s.Out))}
		s.Out = s.Out[:k]
	}
	if err != nil {
		s.Status, s.Why, s.Out = "failed", []string{err.Error()}, ""
	}
	s.Ended = r.ms()
	return s.told(), s, r.save(s)
}

func (s *Step) told() string {
	if s.Status == "failed" {
		return "The tool could not do this: " + strings.Join(s.Why, " ")
	}
	out := fence(s.Name, s.Out)
	if len(s.Why) > 0 {
		out += "\n" + s.Why[0]
	}
	return out
}

func (s *Step) at(task string, item, round, try, seq int) bool {
	return s.Task == task && s.Item == item && s.Round == round && s.Try == try && s.Seq == seq
}

// earlier finds a finished step of a run that goes on.
func (r *Run) earlier(kind, task string, item, round, try, seq int, h string) *Step {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.Past {
		if s.Kind == kind && s.at(task, item, round, try, seq) && s.Hash == h && (s.Status == "done" || kind == "tool" && s.Status == "failed") {
			return s
		}
	}
	return nil
}

// Sum is a short fingerprint of a text.
func Sum(s string) string { return hash(s) }

func hash(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:16]) }

// request sends one request, or finds its answer in the journal or among earlier answers.
func (r *Run) request(ctx context.Context, t *sheet.Task, a *sheet.Agent, msgs []message, tools bool, item, round, try, seq int) (Reply, *Step, error) {
	m := r.Sheet.ModelOf(a)
	spec, err := r.Env.Model(m)
	if err != nil {
		return Reply{}, nil, err
	}
	b := body(spec.Name, a, msgs, tools)
	h := hash(m + "\x00" + string(b))
	if s := r.earlier("request", t.Name, item, round, try, seq, h); s != nil {
		var p Reply
		if json.Unmarshal([]byte(s.Out), &p) == nil {
			return p, s, nil
		}
	}
	if err := r.next(ctx); err != nil {
		return Reply{}, nil, err
	}
	s := &Step{Task: t.Name, Item: item, Round: round, Try: try, Seq: seq, Line: t.Line, Kind: "request", Name: m, Hash: h, In: shown(msgs), Began: r.ms()}
	if t.Cache && !tools && try == 1 && r.Env.Kept != nil {
		if p, ok := r.Env.Kept(h); ok {
			s.Status, s.Cached, s.Ended, s.Out = "done", true, r.ms(), pack(p)
			return p, s, r.save(s)
		}
	}
	l := r.Sheet.Limits
	if int64(len(b)) > l.PromptMax {
		return Reply{}, nil, fmt.Errorf("the request has %d bytes, the sheet allows %d (prompt_bytes). It was not sent", len(b), l.PromptMax)
	}
	most := spec.Most(len(b), a.AnswerTokens)
	r.mu.Lock()
	switch {
	case r.requests >= l.Requests:
		err = fmt.Errorf("the run has used all %d requests the sheet allows", l.Requests)
	case r.spent+most > l.Cost:
		err = fmt.Errorf("the next request could cost up to %s. With the %s already used it could pass the limit of %s, so it was not sent", sheet.Dollars(most), sheet.Dollars(r.spent), sheet.Dollars(l.Cost))
	default:
		r.spent += most
		r.requests++
	}
	r.mu.Unlock()
	if err != nil {
		return Reply{}, nil, err
	}
	purse := func(int64) {}
	settle := func(paid int64) {
		r.mu.Lock()
		r.spent += paid - most
		r.mu.Unlock()
		purse(paid)
	}
	if r.Env.Take != nil {
		if purse, err = r.Env.Take(most); err != nil {
			r.mu.Lock()
			r.spent -= most
			r.requests--
			r.mu.Unlock()
			return Reply{}, nil, err
		}
	}
	s.Status, s.Cost = "asked", most
	if err := r.save(s); err != nil {
		settle(0)
		return Reply{}, nil, err // without a note in the journal nothing is sent
	}
	var p Reply
	if r.Env.Step != nil {
		r.Env.Step(t.Name, item, round, try)
	}
	for wait := 0; ; wait++ {
		p, err = r.Env.Ask(ctx, m, b)
		var tr *Trouble
		if err == nil || !errors.As(err, &tr) || !tr.Later || wait == 2 || r.Env.Pause == 0 {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(r.Env.Pause << (2 * wait)):
		}
		if r.next(ctx) != nil {
			break
		}
	}
	s.Ended = r.ms()
	if err != nil {
		var tr *Trouble
		if !errors.As(err, &tr) {
			tr = &Trouble{Text: err.Error()}
		}
		s.Why = []string{tr.Text}
		switch {
		case tr.Unsure:
			s.Status = "unsure" // the money stays set aside
			settle(most)
			err = stopWith("unsure", "%s", tr.Text)
		case tr.Paid:
			s.Status = "failed"
			settle(most)
		default:
			s.Status, s.Cost = "refused", 0
			settle(0)
			r.mu.Lock()
			r.requests--
			r.mu.Unlock()
		}
		if e := r.save(s); e != nil {
			return p, s, e
		}
		return p, s, err
	}
	s.Status, s.TokensIn, s.TokensOut, s.Out = "done", p.In, p.Out, pack(p)
	s.Cost = spec.Cost(p.In, p.Out)
	if p.In == 0 && p.Out == 0 && most > 0 {
		s.Cost = most
		s.Why = []string{"The service did not say how many tokens it used. The most it could be is counted."}
	}
	settle(s.Cost)
	if err := r.save(s); err != nil {
		return p, s, err
	}
	if t.Cache && !tools && try == 1 && r.Env.Keep != nil && !p.Cut {
		r.Env.Keep(h, p)
	}
	return p, s, nil
}

func pack(p Reply) string { b, _ := json.Marshal(p); return string(b) }

// shown writes a request for the journal.
func shown(msgs []message) string {
	out := []string{}
	for _, m := range msgs {
		s := m.Content
		for _, c := range m.Calls {
			s += "\nuse " + c.Function.Name + " " + c.Function.Args
		}
		out = append(out, "— "+m.Role+" —\n"+strings.TrimSpace(s))
	}
	return strings.Join(out, "\n\n")
}
