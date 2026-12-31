package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/imranbru99/praisonai-alternative-source-code/internal/crew"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/platform"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/sheet"
)

const (
	minute = time.Minute
	atOnce = 6 // runs under way on this server
	perWS  = 3 // and of one workspace
)

// Order is what somebody or something wants to run.
type Order struct {
	Sheet    int64
	User     int64
	Via      string // person, api, schedule, webhook, form, practice
	Slot     string // the same slot never runs twice
	Inputs   map[string]string
	Practice string // the name of a test: its written answers take the place of the model
	Version  int64  // only for practice
	Token    string
	At       int64 // for the demo
}

// begin puts a run in the queue. With a slot that was used before, it returns that run and false.
func (s *service) begin(ws int64, o Order) (int64, bool, error) {
	h, err := s.sheetOf(ws, o.Sheet)
	if err != nil {
		return 0, false, err
	}
	n := h.I("current")
	if o.Practice != "" && o.Version > 0 {
		n = o.Version
	}
	if n == 0 {
		return 0, false, userErr("No version of “%s” is in force yet. A manager or an owner has to approve one.", h.S("name"))
	}
	v, err := s.version(o.Sheet, n)
	if err != nil {
		return 0, false, err
	}
	st, err := checked(v.S("text"))
	if err != nil {
		return 0, false, err
	}
	if o.Slot != "" {
		if was, _ := s.a.DB.One("SELECT id FROM takes WHERE sheet_id=? AND via=? AND slot=?", o.Sheet, o.Via, o.Slot); was != nil {
			return was.I("id"), false, nil
		}
	}
	papers := map[string]string{}
	if o.Practice != "" {
		i := slices.IndexFunc(st.Tests, func(t *sheet.Test) bool { return t.Name == o.Practice })
		if i < 0 {
			return 0, false, userErr("This version has no such test.")
		}
		o.Inputs = st.Tests[i].Inputs
	} else {
		for _, p := range st.Papers() {
			r, err := s.a.DB.One("SELECT body FROM papers WHERE workspace_id=? AND name=?", ws, p)
			if err != nil {
				return 0, false, err
			}
			if r == nil {
				return 0, false, userErr("The paper “%s” is not in this workspace.", p)
			}
			papers[p] = r.S("body")
		}
		for _, m := range st.Models() {
			if _, _, err := s.model(ws, m); err != nil {
				return 0, false, sentence(err)
			}
		}
	}
	in, err := st.Fill(o.Inputs)
	if err != nil {
		return 0, false, sentence(err)
	}
	if o.Practice == "" {
		if err := s.a.Spend(ws, "runs", 1); err != nil {
			return 0, false, err
		}
	}
	at := s.unix()
	if o.At > 0 {
		at = o.At
	}
	var id int64
	again := false
	err = s.all(func(t tx) error {
		r := Row{"workspace_id": ws, "sheet_id": o.Sheet, "version": n, "user_id": o.User, "via": o.Via, "practice": o.Practice, "token": o.Token, "inputs": pack(in), "day": crew.Today(time.Unix(at, 0).In(zone(h))), "created_at": at}
		if o.Slot != "" {
			if was := t.num("SELECT id FROM takes WHERE sheet_id=? AND via=? AND slot=?", o.Sheet, o.Via, o.Slot); was > 0 {
				id, again = was, true
				return nil
			}
			r["slot"] = o.Slot
		}
		var err error
		if id, err = t.insert("takes", r); err != nil {
			return err
		}
		for k, p := range papers {
			if _, err := t.insert("takepapers", Row{"take_id": id, "name": k, "text": p}); err != nil {
				return err
			}
		}
		return nil
	})
	if (err != nil || again) && o.Practice == "" {
		s.a.Meter(ws, "runs", -1)
	}
	if err != nil {
		return 0, false, err
	}
	s.live(ws, id)
	s.nudge()
	return id, !again, nil
}

// loop hands waiting runs to workers.
func (s *service) loop() {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.bg.Done():
			return
		case <-t.C:
		case <-s.wake:
		}
		for s.next() {
		}
	}
}

func (s *service) next() bool {
	if s.leave.Load() || s.bg.Err() != nil || s.hold.Load() {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all := 0
	for _, n := range s.busy {
		all += n
	}
	if all >= atOnce {
		return false
	}
	rs, err := s.a.DB.All("SELECT MIN(t.id) id,t.workspace_id FROM takes t JOIN workspaces w ON w.id=t.workspace_id WHERE t.status='queued' AND w.status='active' GROUP BY t.workspace_id ORDER BY MIN(t.id)")
	if err != nil {
		return false
	}
	for _, r := range rs {
		ws := r.I("workspace_id")
		if s.busy[ws] >= perWS {
			continue
		}
		if n, err := s.a.DB.Changed("UPDATE takes SET status='running',started_at=CASE WHEN started_at=0 THEN ? ELSE started_at END WHERE id=? AND status='queued'", s.unix(), r.I("id")); err != nil || n == 0 {
			continue
		}
		s.busy[ws]++
		s.crews.Add(1)
		go func() {
			defer s.crews.Done()
			defer func() {
				s.mu.Lock()
				s.busy[ws]--
				s.mu.Unlock()
				s.nudge()
			}()
			s.work(r.I("id"))
		}()
		return true
	}
	return false
}

func stepsOf(db *platform.DB, take int64) ([]*crew.Step, error) {
	rs, err := db.All("SELECT id,body FROM steps WHERE take_id=? ORDER BY id", take)
	if err != nil {
		return nil, err
	}
	out := []*crew.Step{}
	for _, r := range rs {
		x := &crew.Step{}
		if err := json.Unmarshal([]byte(r.S("body")), x); err != nil {
			return nil, err
		}
		x.ID = r.I("id")
		out = append(out, x)
	}
	return out, nil
}

// work does one run from the queue to its end.
func (s *service) work(id int64) {
	t, err := s.a.DB.One("SELECT * FROM takes WHERE id=?", id)
	if err != nil || t == nil {
		return
	}
	defer func() {
		if v := recover(); v != nil {
			slog.Error("run broke off", "run", id, "value", v)
			_, _ = s.a.DB.Run("UPDATE takes SET status='failed',error='The program had a problem of its own. It is in the log of the server.',ended_at=? WHERE id=?", s.unix(), id)
		}
	}()
	ws := t.I("workspace_id")
	o, err := s.perform(t)
	if err != nil {
		slog.Error("run could not begin", "run", id, "err", err)
		o = crew.Outcome{Status: "failed", Error: "This run could not begin."}
	}
	if o.Status == "stopped" && s.leave.Load() && s.a.DB.Int("SELECT stop FROM takes WHERE id=?", id) == 0 {
		// the program ends, not the run
		_, _ = s.a.DB.Run("UPDATE takes SET status='queued' WHERE id=?", id)
		return
	}
	if e := s.finish(t, o); e != nil {
		slog.Error("run could not be stored", "run", id, "err", e)
		return
	}
	s.live(ws, id)
	s.tell(t, o)
}

func (s *service) finish(t Row, o crew.Outcome) error {
	return s.all(func(x tx) error {
		if err := x.run("DELETE FROM takefiles WHERE take_id=?", t.I("id")); err != nil {
			return err
		}
		for k, v := range o.Files {
			if _, err := x.insert("takefiles", Row{"take_id": t.I("id"), "name": k, "text": v}); err != nil {
				return err
			}
		}
		say := o.Error
		if say != "" {
			say = sentence(errors.New(say)).Error()
		}
		return x.run("UPDATE takes SET status=?,stop=0,result=?,is_table=?,error=?,task=?,line=?,cost=?,asked=?,ended_at=? WHERE id=?", o.Status, o.Result, o.Table, say, o.Task, o.Line, o.Cost, o.Asked, s.unix(), t.I("id"))
	})
}

// tell informs the person a run belongs to.
func (s *service) tell(t Row, o crew.Outcome) {
	if t.S("practice") != "" {
		return
	}
	h, _ := s.a.DB.One("SELECT * FROM sheets WHERE id=?", t.I("sheet_id"))
	uid := t.I("user_id")
	if t.S("via") == "form" {
		uid = h.I("user_id")
		if o.Status == "done" {
			return
		}
	}
	if uid == 0 || s.a.DB.Int("SELECT COUNT(*) FROM members WHERE workspace_id=? AND user_id=?", t.I("workspace_id"), uid) == 0 {
		return
	}
	word := map[string]string{"done": "is done", "failed": "failed", "stopped": "was stopped", "unsure": "needs a decision"}[o.Status]
	s.a.Notify(uid, "“"+sheet.Short(h.S("name"), 60)+"” "+word, fmt.Sprintf("/app/takes/%d", t.I("id")))
}

// perform sets up the surroundings of a run: its own version, its own copies of the papers, the purse and the journal.
func (s *service) perform(t Row) (crew.Outcome, error) {
	id, ws := t.I("id"), t.I("workspace_id")
	v, err := s.version(t.I("sheet_id"), t.I("version"))
	if err != nil {
		return crew.Outcome{}, err
	}
	st, err := checked(v.S("text"))
	if err != nil {
		return crew.Outcome{}, err
	}
	past, err := stepsOf(s.a.DB, id)
	if err != nil {
		return crew.Outcome{}, err
	}
	save := func(x *crew.Step) error {
		b, err := json.Marshal(x)
		if err != nil {
			return err
		}
		if x.ID == 0 {
			x.ID, err = s.a.DB.Insert("steps", Row{"take_id": id, "kind": x.Kind, "status": x.Status, "cost": x.Cost, "body": string(b)})
		} else {
			_, err = s.a.DB.Run("UPDATE steps SET status=?,cost=?,body=? WHERE id=?", x.Status, x.Cost, string(b), x.ID)
		}
		if x.Kind != "check" || x.Status == "failed" {
			s.live(ws, id)
		}
		return err
	}
	if t.S("practice") != "" {
		for _, x := range st.Tests {
			if x.Name == t.S("practice") {
				if _, err := s.a.DB.Run("DELETE FROM steps WHERE take_id=?", id); err != nil {
					return crew.Outcome{}, err
				}
				ids := map[int64]int64{}
				r := crew.Try(s.bg, st, x, t.S("day"), func(y *crew.Step) error {
					n := y.ID
					y.ID = ids[n]
					err := save(y)
					ids[n] = y.ID
					return err
				})
				return r.Outcome, nil
			}
		}
		return crew.Outcome{}, errGone
	}
	r := &crew.Run{Sheet: st, Inputs: texts(t.S("inputs")), Date: t.S("day"), Past: past, Env: crew.Env{
		Model: s.spec(ws),
		Ask: func(c context.Context, m string, b []byte) (crew.Reply, error) {
			_, sv, err := s.model(ws, m)
			if err != nil {
				return crew.Reply{}, &crew.Trouble{Text: sentence(err).Error()}
			}
			return sv.Ask(c, b)
		},
		Paper: func(n string) (string, error) {
			p, err := s.a.DB.One("SELECT text FROM takepapers WHERE take_id=? AND name=?", id, n)
			if err == nil && p == nil {
				err = fmt.Errorf("there is no paper “%s”", n)
			}
			return p.S("text"), err
		},
		Fetch: crew.Fetcher(s.a.Cfg.AllowPrivateNet),
		Save:  save,
		Take:  func(most int64) (func(int64), error) { return s.take(ws, most) },
		Kept: func(h string) (crew.Reply, bool) {
			var p crew.Reply
			x, _ := s.a.DB.One("SELECT reply FROM answers WHERE workspace_id=? AND hash=?", ws, h)
			return p, x != nil && json.Unmarshal([]byte(x.S("reply")), &p) == nil
		},
		Keep: func(h string, p crew.Reply) {
			_, _ = s.a.DB.Run("INSERT INTO answers(workspace_id,hash,reply,created_at) VALUES(?,?,?,?) ON CONFLICT DO NOTHING", ws, h, pack(p), s.unix())
		},
		Stop: func() bool {
			return s.leave.Load() || s.a.DB.Int("SELECT t.stop FROM takes t JOIN workspaces w ON w.id=t.workspace_id AND w.status='active' WHERE t.id=? UNION ALL SELECT 1 LIMIT 1", id) != 0
		},
		Now: s.now, Pause: 2 * time.Second,
	}}
	return r.Do(context.WithoutCancel(s.bg)), nil
}

func (s *service) takeOf(ws, id int64) (Row, error) { return s.a.Record("takes", ws, id) }

// stop ends a run after the requests that are out.
func (s *service) stop(t Row) error {
	n, err := s.a.DB.Changed("UPDATE takes SET status='stopped',error='The run was stopped before it began.',ended_at=? WHERE id=? AND status='queued' AND NOT EXISTS(SELECT 1 FROM steps WHERE take_id=takes.id)", s.unix(), t.I("id"))
	if err != nil {
		return err
	}
	if n == 0 {
		n, err = s.a.DB.Changed("UPDATE takes SET stop=1 WHERE id=? AND status IN('queued','running')", t.I("id"))
	}
	if err == nil && n == 0 {
		err = userErr("This run is already over.")
	}
	s.live(t.I("workspace_id"), t.I("id"))
	return err
}

// resume lets a run go on. again allows a request with an unknown outcome to be sent once more.
func (s *service) resume(t Row, again bool) error {
	if t.S("practice") != "" {
		return userErr("A practice run does not go on. Begin it again.")
	}
	st := t.S("status")
	if st == "unsure" && !again {
		return userErr("First decide about the request whose outcome is not known.")
	}
	if st != "failed" && st != "stopped" && st != "unsure" {
		return userErr("Only a run that failed or was stopped can go on.")
	}
	err := s.all(func(x tx) error {
		res, err := x.Exec("UPDATE takes SET status='queued',stop=0,error='',ended_at=0 WHERE id=? AND status=?", t.I("id"), st)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return userErr("Somebody else was faster. Look at the run again.")
		}
		if !again {
			return nil
		}
		rows, err := x.Query("SELECT id,body FROM steps WHERE take_id=? AND kind='request' AND status='unsure'", t.I("id"))
		if err != nil {
			return err
		}
		change := map[int64]string{}
		for rows.Next() {
			var id int64
			var b string
			var p crew.Step
			if err := errors.Join(rows.Scan(&id, &b), json.Unmarshal([]byte(b), &p)); err != nil {
				_ = rows.Close()
				return err
			}
			p.Status = "lost"
			p.Why = append(p.Why, "Asked again on demand. The first request may have been paid as well.")
			change[id] = pack(p)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for id, b := range change {
			if err := x.run("UPDATE steps SET status='lost',body=? WHERE id=?", b, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.live(t.I("workspace_id"), t.I("id"))
		s.nudge()
	}
	return err
}

// Scene is a task on the page of a run.
type Scene struct {
	*sheet.Task
	State string
	Steps []*Moment
	Cost  int64
	Asked int
	Why   string
	Out   string
	Table *sheet.Table
}

// Moment is a step on the page of a run.
type Moment struct {
	*crew.Step
	Out, Took, Money string
	Reply            crew.Reply
}

func scenes(st *sheet.Sheet, steps []*crew.Step, run Row) ([]*Scene, map[string]string) {
	out, by, state := []*Scene{}, map[string]*Scene{}, map[string]string{}
	for _, t := range st.Tasks {
		x := &Scene{Task: t, State: "open"}
		by[t.Name] = x
		out = append(out, x)
	}
	for _, p := range steps {
		x := by[p.Task]
		if x == nil {
			continue
		}
		if p.Kind == "request" {
			x.Cost += p.Cost
			if !p.Cached && p.Status != "refused" {
				x.Asked++
			}
		}
		if p.Kind == "task" {
			if p.Status == "old" {
				continue
			}
			x.State, x.Out, x.Why = p.Status, p.Out, strings.Join(p.Why, " ")
			if p.Table {
				x.Table, _ = sheet.ReadTable(p.Out)
			}
			continue
		}
		if p.Kind == "unit" && p.Item == 0 {
			if len(p.Why) > 0 {
				x.Why = strings.Join(p.Why, " ")
			}
			continue
		}
		if p.Kind == "check" && p.Status == "old" || p.Kind == "tool" && p.Round == 0 && p.Status == "old" {
			continue
		}
		if x.State == "open" {
			x.State = "begun"
		}
		m := &Moment{Step: p, Out: p.Out}
		if p.Kind == "request" {
			if json.Unmarshal([]byte(p.Out), &m.Reply) == nil {
				m.Out = m.Reply.Text
				for _, c := range m.Reply.Calls {
					m.Out += "\nuse " + c.Function.Name + " " + c.Function.Args
				}
				m.Out = strings.TrimSpace(m.Out)
			}
			m.Money = sheet.Dollars(p.Cost)
		}
		if p.Ended > p.Began {
			m.Took = fmt.Sprintf("%.1f s", float64(p.Ended-p.Began)/1000)
		}
		x.Steps = append(x.Steps, m)
	}
	over := run.S("status") != "running" && run.S("status") != "queued"
	for _, x := range out {
		if x.State == "begun" && over {
			x.State = "broken off"
		}
		if run.S("status") == "unsure" && run.S("task") == x.Name {
			x.State = "unsure"
		}
		state[x.Name] = x.State
	}
	return out, state
}

func (s *service) takeRoutes() {
	a := s.a
	a.Member("GET /app/takes", "viewer", func(c *ctx) error {
		st := c.F("status")
		pg := max(1, (Row{"n": c.F("page")}).I("n"))
		only := (Row{"n": c.F("sheet")}).I("n")
		rows, err := a.DB.All("SELECT t.*,s.name FROM takes t JOIN sheets s ON s.id=t.sheet_id WHERE t.workspace_id=? AND (?='' OR t.status=?) AND (?=0 OR t.sheet_id=?) ORDER BY t.id DESC LIMIT 51 OFFSET ?", c.WSID(), st, st, only, only, (pg-1)*50)
		if err != nil {
			return err
		}
		more := len(rows) > 50
		rows = rows[:min(50, len(rows))]
		return c.Render("takes", Row{"Usd": sheet.Dollars, "Title": "Runs", "Rows": rows, "Status": st, "Only": only, "Page": pg, "Next": pg + 1, "Prev": pg - 1, "More": more, "Name": s.people(c.WSID()), "States": []string{"queued", "running", "done", "failed", "stopped", "unsure"}})
	})
	a.Member("GET /app/takes/export.csv", "viewer", func(c *ctx) error {
		rows, err := a.DB.All("SELECT t.*,s.name FROM takes t JOIN sheets s ON s.id=t.sheet_id WHERE t.workspace_id=? ORDER BY t.id DESC LIMIT 50000", c.WSID())
		if err != nil {
			return err
		}
		who := s.people(c.WSID())
		out := [][]string{{"id", "sheet", "version", "started_by", "way", "practice", "status", "requests", "cost_dollars", "error", "created_at", "ended_at"}}
		for _, r := range rows {
			out = append(out, []string{r.S("id"), r.S("name"), r.S("version"), who(r["user_id"]), r.S("via"), r.S("practice"), r.S("status"), r.S("asked"), strings.TrimPrefix(sheet.Dollars(r.I("cost")), "$"), r.S("error"), stampOf(r.I("created_at")), stampOf(r.I("ended_at"))})
		}
		return sendCSV(c, "runs.csv", out)
	})
	a.Member("GET /app/sheets/{id}/takes", "viewer", func(c *ctx) error {
		h, d, err := s.top(c, "takes")
		if err != nil {
			return err
		}
		d["Rows"], err = a.DB.All("SELECT * FROM takes WHERE sheet_id=? ORDER BY id DESC LIMIT 100", h.I("id"))
		if err != nil {
			return err
		}
		d["Usd"] = sheet.Dollars
		return c.Render("sheettakes", d)
	})
	a.Member("POST /app/sheets/{id}/start", "editor", func(c *ctx) error {
		h, err := s.sheetOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		o := Order{Sheet: h.I("id"), User: c.UID(), Via: "person"}
		if p := c.R.FormValue("practice"); p != "" {
			o.Via, o.Practice, o.Version = "practice", p, (Row{"n": c.F("version")}).I("n")
		} else {
			v, err := s.shown(h)
			if err != nil {
				return err
			}
			if x := c.F("once"); x != "" { // a second click on the same form
				o.Slot = "form:" + platform.Hash(x)
			}
			o.Inputs = filled(c, known(v))
		}
		id, _, err := s.begin(c.WSID(), o)
		if err != nil {
			return err
		}
		c.Audit("run.start", h.S("name"))
		return c.Go(fmt.Sprintf("/app/takes/%d", id), "")
	})
	a.Member("GET /app/takes/{id}", "viewer", func(c *ctx) error {
		t, err := s.takeOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		h, err := s.sheetOf(c.WSID(), t.I("sheet_id"))
		if err != nil {
			return err
		}
		v, err := s.version(h.I("id"), t.I("version"))
		if err != nil {
			return err
		}
		steps, err := stepsOf(a.DB, t.I("id"))
		if err != nil {
			return err
		}
		st := known(v)
		sc, state := scenes(st, steps, t)
		d := Row{"Title": h.S("name"), "T": t, "H": h, "V": v, "St": st, "Scenes": sc, "Lines": numbered(v.S("text"), st, state), "Name": s.people(c.WSID()), "Colour": colour(t.I("version")), "ColourName": colourName(t.I("version")), "Inputs": form(st, texts(t.S("inputs"))), "Limit": sheet.Dollars(st.Limits.Cost)}
		d["Over"] = t.S("status") != "running" && t.S("status") != "queued"
		d["Paid"] = sheet.Dollars(a.DB.Int("SELECT SUM(cost) FROM steps WHERE take_id=? AND kind='request'", t.I("id")))
		if t.B("is_table") {
			d["Table"], _ = sheet.ReadTable(t.S("result"))
		}
		d["Files"], err = a.DB.All("SELECT id,name,length(CAST(text AS BLOB)) size FROM takefiles WHERE take_id=? ORDER BY name", t.I("id"))
		if err != nil {
			return err
		}
		d["Papers"], err = a.DB.All("SELECT id,name,length(CAST(text AS BLOB)) size FROM takepapers WHERE take_id=? ORDER BY name", t.I("id"))
		if err != nil {
			return err
		}
		return c.Render("take", d)
	})
	a.Member("GET /app/takes/{id}/{what}/{file}", "viewer", func(c *ctx) error {
		t, err := s.takeOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		tb := map[string]string{"files": "takefiles", "papers": "takepapers"}[c.R.PathValue("what")]
		if tb == "" {
			return errGone
		}
		f, err := a.DB.One("SELECT * FROM "+tb+" WHERE id=? AND take_id=?", c.ID("file"), t.I("id"))
		if err != nil || f == nil {
			return errGoneOr(err)
		}
		return send(c, f.S("name"), "text/plain; charset=utf-8", safeFile(f.S("name"), f.S("text")))
	})
	a.Member("GET /app/takes/{id}/journal.json", "viewer", func(c *ctx) error {
		t, err := s.takeOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		steps, err := stepsOf(a.DB, t.I("id"))
		if err != nil {
			return err
		}
		b, _ := json.MarshalIndent(Row{"run": apiTake(t), "steps": steps}, "", "  ")
		return send(c, fmt.Sprintf("run-%d.json", t.I("id")), "application/json", string(b))
	})
	a.Member("POST /app/takes/{id}/{what}", "editor", func(c *ctx) error {
		t, err := s.takeOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		here, say := fmt.Sprintf("/app/takes/%d", t.I("id")), ""
		switch w := c.R.PathValue("what"); w {
		case "stop":
			err, say = s.stop(t), "The run ends after the requests that are out."
		case "resume":
			err, say = s.resume(t, false), "The run goes on. What is finished is not paid again."
		case "again":
			err, say = s.resume(t, true), "The request is sent once more."
		case "delete":
			if t.I("user_id") != c.UID() && !c.Can("manager") {
				return platform.ErrForbidden
			}
			n, e := a.DB.Changed("DELETE FROM takes WHERE id=? AND status NOT IN('queued','running')", t.I("id"))
			if e == nil && n == 0 {
				e = userErr("Stop the run before you delete it.")
			}
			err, say, here = e, "The run and everything it kept is deleted.", "/app/takes"
		default:
			return errGone
		}
		if err != nil {
			return err
		}
		c.Audit("run."+c.R.PathValue("what"), t.S("id"))
		return c.Go(here, say)
	})
}

// safeFile keeps a spreadsheet from running a cell that a model or a page wrote.
func safeFile(name, text string) string {
	low := strings.ToLower(name)
	if !strings.HasSuffix(low, ".csv") && !strings.HasSuffix(low, ".tsv") {
		return text
	}
	t, err := sheet.ReadTable(text)
	if err != nil {
		return text
	}
	for i := range t.Cols {
		t.Cols[i] = harmless(t.Cols[i])
	}
	for _, r := range t.Rows {
		for i := range r {
			r[i] = harmless(r[i])
		}
	}
	return t.String()
}

func stampOf(n int64) string {
	if n == 0 {
		return ""
	}
	return time.Unix(n, 0).UTC().Format(time.RFC3339)
}

func (s *service) testAll(c context.Context, st *sheet.Sheet) []crew.Tested {
	out := []crew.Tested{}
	for _, x := range st.Tests {
		out = append(out, crew.Try(c, st, x, crew.Today(s.now().UTC()), nil))
	}
	return out
}
