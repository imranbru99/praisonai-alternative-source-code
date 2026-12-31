package app

import (
	"encoding/csv"
	"fmt"
	"strconv"
	"strings"

	"github.com/imranbru99/praisonai-alternative-source-code/internal/crew"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/platform"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/sheet"
)

const maxSheet = 200 << 10

// textOf reads a file from a form. Browsers send other line ends.
func textOf(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	return s
}

// checked reads a file and refuses it when it has mistakes.
func checked(text string) (*sheet.Sheet, error) {
	if len(text) > maxSheet {
		return nil, userErr("A sheet can have 200 kB.")
	}
	s, fs := sheet.Parse(text)
	if s != nil && !sheet.Failed(fs) {
		return s, nil
	}
	for _, f := range fs {
		if f.Level == "error" {
			return nil, userErr("Line %d, column %d: %s %s", f.Line, f.Col, f.Msg, f.Fix)
		}
	}
	return nil, userErr("The file cannot be read.")
}

// known reads a stored version.
func known(v Row) *sheet.Sheet {
	if v == nil {
		return nil
	}
	s, _ := sheet.Parse(v.S("text"))
	return s
}

func (s *service) sheetOf(ws, id int64) (Row, error) { return s.a.Record("sheets", ws, id) }

func (s *service) version(sheetID, n int64) (Row, error) {
	v, err := s.a.DB.One("SELECT * FROM versions WHERE sheet_id=? AND n=?", sheetID, n)
	if err == nil && v == nil {
		err = errGone
	}
	return v, err
}

// Pushed is a version that was just added.
type Pushed struct {
	Sheet, Version int64
	Name, Status   string
	Changes        []sheet.Change
}

// moved says that somebody else was faster.
type moved struct{ latest int64 }

func (m moved) Error() string {
	return fmt.Sprintf("there is a newer version %d in the meantime", m.latest)
}

// push adds a version. sheetID 0 begins a new sheet. base is the version the writer began with.
func (s *service) push(ws, uid, sheetID, base int64, text, note string) (Pushed, error) {
	now, err := checked(text)
	if err != nil {
		return Pushed{}, err
	}
	p := Pushed{Sheet: sheetID, Name: now.Name}
	if sheetID == 0 {
		w, err := s.a.DB.One("SELECT * FROM workspaces WHERE id=?", ws)
		if err != nil {
			return p, err
		}
		if lim, ok := s.a.PlanOf(w).Limits["sheets"]; ok && lim >= 0 && s.a.DB.Int("SELECT COUNT(*) FROM sheets WHERE workspace_id=?", ws) >= lim {
			return p, userErr("Your plan includes %d sheets. Upgrade to add more.", lim)
		}
	}
	err = s.all(func(t tx) error {
		if t.num("SELECT COUNT(*) FROM sheets WHERE workspace_id=? AND name=? AND id<>?", ws, now.Name, sheetID) > 0 {
			return userErr("There already is a sheet with the name “%s”.", now.Name)
		}
		var was *sheet.Sheet
		h := Row{}
		if sheetID == 0 {
			if p.Sheet, err = t.insert("sheets", Row{"workspace_id": ws, "user_id": uid, "name": now.Name, "created_at": s.unix(), "updated_at": s.unix()}); err != nil {
				return err
			}
		} else {
			if h, err = t.one("SELECT * FROM sheets WHERE id=? AND workspace_id=?", sheetID, ws); err != nil {
				return err
			}
			if h == nil {
				return errGone
			}
			if h.I("latest") != base {
				return moved{h.I("latest")}
			}
			last, err := t.one("SELECT * FROM versions WHERE sheet_id=? AND n=?", sheetID, base)
			if err != nil {
				return err
			}
			if last != nil && last.S("text") == text {
				p.Version, p.Status, p.Changes = base, last.S("status"), []sheet.Change{}
				return nil
			}
			v, err := t.one("SELECT * FROM versions WHERE sheet_id=? AND n=?", sheetID, h.I("current"))
			if err != nil {
				return err
			}
			was = known(v)
		}
		p.Version, p.Changes = h.I("latest")+1, sheet.Compare(was, now)
		wide := sheet.Widens(p.Changes)
		p.Status = vCurrent
		if wide {
			p.Status = vWaiting
		}
		if _, err := t.insert("versions", Row{"sheet_id": p.Sheet, "n": p.Version, "text": text, "note": clean(note, 300), "status": p.Status, "wider": wide, "against": h.I("current"), "user_id": uid, "created_at": s.unix()}); err != nil {
			return err
		}
		if err := t.run("UPDATE versions SET status=? WHERE sheet_id=? AND n<? AND status=?", vReplaced, p.Sheet, p.Version, vWaiting); err != nil {
			return err
		}
		if !wide {
			if err := t.run("UPDATE versions SET status=? WHERE sheet_id=? AND n<? AND status=?", vEarlier, p.Sheet, p.Version, vCurrent); err != nil {
				return err
			}
			return t.run("UPDATE sheets SET latest=?,current=?,name=?,updated_at=? WHERE id=?", p.Version, p.Version, now.Name, s.unix(), p.Sheet)
		}
		if h.I("current") == 0 {
			return t.run("UPDATE sheets SET latest=?,name=?,updated_at=? WHERE id=?", p.Version, now.Name, s.unix(), p.Sheet)
		}
		return t.run("UPDATE sheets SET latest=?,updated_at=? WHERE id=?", p.Version, s.unix(), p.Sheet)
	})
	if err != nil {
		return p, err
	}
	if p.Status == vWaiting && len(p.Changes) > 0 {
		for _, m := range s.deciders(ws, uid) {
			s.a.Notify(m, "Version "+strconv.FormatInt(p.Version, 10)+" of “"+sheet.Short(now.Name, 60)+"” may do more and waits for you", fmt.Sprintf("/app/sheets/%d/versions/%d", p.Sheet, p.Version))
		}
	}
	return p, nil
}

// deciders lists the people other than uid who may approve.
func (s *service) deciders(ws, uid int64) []int64 {
	rs, _ := s.a.DB.All("SELECT m.user_id FROM members m JOIN users u ON u.id=m.user_id WHERE m.workspace_id=? AND m.role IN('manager','owner') AND u.status='active' AND m.user_id<>?", ws, uid)
	out := []int64{}
	for _, r := range rs {
		out = append(out, r.I("user_id"))
	}
	return out
}

// mayDecide says whether somebody can approve a version, and why not.
func (s *service) mayDecide(ws, uid int64, manager bool, v Row) (bool, string) {
	if !manager {
		return false, "A manager or an owner decides about this version."
	}
	if v.I("user_id") == uid && len(s.deciders(ws, uid)) > 0 {
		return false, "You wrote this version, so another manager or owner has to approve it."
	}
	return true, ""
}

// decide approves or refuses a waiting version. against is the version in force that the person compared it with.
func (s *service) decide(ws, uid int64, manager bool, sheetID, n, against int64, yes bool, say string) error {
	if _, err := s.sheetOf(ws, sheetID); err != nil {
		return err
	}
	v, err := s.version(sheetID, n)
	if err != nil {
		return err
	}
	if ok, why := s.mayDecide(ws, uid, manager, v); !ok && (yes || !manager) {
		return userErr("%s", why)
	}
	now, err := checked(v.S("text"))
	if err != nil {
		return err
	}
	err = s.all(func(t tx) error {
		h, err := t.one("SELECT * FROM sheets WHERE id=? AND workspace_id=?", sheetID, ws)
		if err != nil || h == nil {
			return errGoneOr(err)
		}
		if t.num("SELECT COUNT(*) FROM versions WHERE sheet_id=? AND n=? AND status=?", sheetID, n, vWaiting) == 0 {
			return userErr("This version no longer waits for a decision.")
		}
		if h.I("current") != against {
			return userErr("Another version came into force since you opened the comparison. Look at it again.")
		}
		st := vRefused
		if yes {
			st = vCurrent
			if t.num("SELECT COUNT(*) FROM sheets WHERE workspace_id=? AND name=? AND id<>?", ws, now.Name, sheetID) > 0 {
				return userErr("There already is a sheet with the name “%s”.", now.Name)
			}
			if err := t.run("UPDATE versions SET status=? WHERE sheet_id=? AND status=?", vEarlier, sheetID, vCurrent); err != nil {
				return err
			}
			if err := t.run("UPDATE sheets SET current=?,name=?,updated_at=? WHERE id=?", n, now.Name, s.unix(), sheetID); err != nil {
				return err
			}
		}
		return t.run("UPDATE versions SET status=?,decided_by=?,decided_at=?,say=? WHERE sheet_id=? AND n=?", st, uid, s.unix(), clean(say, 500), sheetID, n)
	})
	if err != nil {
		return err
	}
	if w := v.I("user_id"); w != uid && s.a.DB.Int("SELECT COUNT(*) FROM members WHERE workspace_id=? AND user_id=?", ws, w) > 0 {
		word := "refused"
		if yes {
			word = "approved"
		}
		s.a.Notify(w, fmt.Sprintf("Version %d of “%s” was %s", n, sheet.Short(now.Name, 60), word), fmt.Sprintf("/app/sheets/%d/versions/%d", sheetID, n))
	}
	return nil
}

func errGoneOr(err error) error {
	if err != nil {
		return err
	}
	return errGone
}

// Numbered is a line of a sheet with what the page shows beside it.
type Numbered struct {
	N           int
	Text, State string
	Task        string
}

func numbered(text string, st *sheet.Sheet, state map[string]string) []Numbered {
	out := []Numbered{}
	for i, l := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		x := Numbered{N: i + 1, Text: l}
		if st != nil {
			for _, t := range st.Tasks {
				if x.N >= t.Line && x.N <= t.End {
					x.Task, x.State = t.Name, state[t.Name]
				}
			}
		}
		out = append(out, x)
	}
	return out
}

// colours are the ones a film crew prints new versions on.
var colours = []string{"white", "blue", "pink", "yellow", "green", "goldenrod", "buff", "salmon", "cherry"}

func colour(n int64) string { return colours[max(0, n-1)%int64(len(colours))] }

func colourName(n int64) string {
	if r := max(0, n-1) / int64(len(colours)); r == 1 {
		return "double " + colour(n)
	} else if r > 1 {
		return fmt.Sprintf("%s, round %d", colour(n), r+1)
	}
	return colour(n)
}

// top loads what every page of a sheet shows.
func (s *service) top(c *ctx, tab string) (Row, Row, error) {
	h, err := s.sheetOf(c.WSID(), c.ID("id"))
	if err != nil {
		return nil, nil, err
	}
	v, err := s.a.DB.One("SELECT * FROM versions WHERE sheet_id=? AND n=?", h.I("id"), h.I("current"))
	if err != nil {
		return nil, nil, err
	}
	wait, err := s.a.DB.One("SELECT * FROM versions WHERE sheet_id=? AND status=? ORDER BY n DESC LIMIT 1", h.I("id"), vWaiting)
	if err != nil {
		return nil, nil, err
	}
	d := Row{"Title": h.S("name"), "H": h, "V": v, "Wait": wait, "Tab": tab, "Colour": colour(h.I("current")), "ColourName": colourName(h.I("current")), "Runs": s.a.DB.Int("SELECT COUNT(*) FROM takes WHERE sheet_id=?", h.I("id")), "Name": s.people(c.WSID())}
	return h, d, nil
}

// shown is the version in force, or the newest one when none is.
func (s *service) shown(h Row) (Row, error) {
	n := h.I("current")
	if n == 0 {
		n = h.I("latest")
	}
	return s.version(h.I("id"), n)
}

// Asked is an input for a form.
type Asked struct {
	*sheet.Input
	Value string
}

func form(st *sheet.Sheet, vals map[string]string) []Asked {
	out := []Asked{}
	for _, i := range st.Inputs {
		v, ok := vals[i.Name]
		if !ok {
			v = i.Default
		}
		out = append(out, Asked{i, v})
	}
	return out
}

// filled reads the inputs of a run from a form.
func filled(c *ctx, st *sheet.Sheet) map[string]string {
	out := map[string]string{}
	for _, i := range st.Inputs {
		out[i.Name] = c.R.FormValue("in_" + i.Name)
	}
	return out
}

func (s *service) spec(ws int64) func(string) (crew.Spec, error) {
	return func(n string) (crew.Spec, error) { p, _, err := s.model(ws, n); return p, err }
}

func (s *service) modelNames(ws int64) []string {
	rs, _ := s.a.DB.All("SELECT name FROM connections WHERE workspace_id=? ORDER BY name", ws)
	out := []string{}
	for _, r := range rs {
		out = append(out, r.S("name"))
	}
	return out
}

func (s *service) paperNames(ws int64) []string {
	rs, _ := s.a.DB.All("SELECT name FROM papers WHERE workspace_id=? ORDER BY name", ws)
	out := []string{}
	for _, r := range rs {
		out = append(out, r.S("name"))
	}
	return out
}

func (s *service) sheetRoutes() {
	a := s.a
	a.Public("GET /docs/file", s.filePage)
	a.Member("GET /app/sheets", "viewer", func(c *ctx) error {
		q := c.F("q")
		rows, err := a.DB.All("SELECT s.*,(SELECT COUNT(*) FROM versions v WHERE v.sheet_id=s.id AND v.status='waiting') waits,(SELECT status FROM takes t WHERE t.sheet_id=s.id ORDER BY id DESC LIMIT 1) last_status,(SELECT created_at FROM takes t WHERE t.sheet_id=s.id ORDER BY id DESC LIMIT 1) last_at,(SELECT id FROM takes t WHERE t.sheet_id=s.id ORDER BY id DESC LIMIT 1) last_id FROM sheets s WHERE workspace_id=? AND (?='' OR name LIKE '%'||?||'%') ORDER BY updated_at DESC,id DESC LIMIT 500", c.WSID(), q, q)
		if err != nil {
			return err
		}
		for _, r := range rows {
			v, err := s.shown(r)
			if err != nil {
				return err
			}
			st := known(v)
			r["about"], r["colour"], r["colour_name"], r["agents"], r["tasks"] = st.About, colour(v.I("n")), colourName(v.I("n")), len(st.Agents), len(st.Tasks)
			r["when"] = planned(r)
		}
		return c.Render("sheets", Row{"Title": "Sheets", "Rows": rows, "Q": q})
	})
	a.Member("GET /app/sheets/export.csv", "viewer", func(c *ctx) error {
		rows, err := a.DB.All("SELECT * FROM sheets WHERE workspace_id=? ORDER BY id", c.WSID())
		if err != nil {
			return err
		}
		out := [][]string{{"id", "name", "version_in_force", "newest_version", "runs", "schedule", "webhook", "public_form"}}
		for _, r := range rows {
			out = append(out, []string{r.S("id"), r.S("name"), r.S("current"), r.S("latest"), fmt.Sprint(a.DB.Int("SELECT COUNT(*) FROM takes WHERE sheet_id=?", r.I("id"))), planned(r), onOff(r.B("hook_on")), onOff(r.B("form_on"))})
		}
		return sendCSV(c, "sheets.csv", out)
	})
	a.Member("GET /app/sheets/new", "editor", func(c *ctx) error {
		text := blank
		for _, e := range ready() {
			if e.File == c.F("like") {
				text = e.Text
			}
		}
		return c.Render("edit", Row{"Title": "New sheet", "Text": text, "Ready": ready(), "Like": c.F("like"), "Base": int64(0)})
	})
	a.Member("POST /app/sheets", "editor", func(c *ctx) error { return s.savePage(c, nil) })
	a.Member("POST /app/sheets/check", "viewer", func(c *ctx) error { return s.checkNow(c) })
	a.Member("GET /app/sheets/{id}", "viewer", func(c *ctx) error {
		h, d, err := s.top(c, "sheet")
		if err != nil {
			return err
		}
		v, err := s.shown(h)
		if err != nil {
			return err
		}
		st := known(v)
		d["Shown"], d["St"], d["Lines"], d["Form"] = v, st, numbered(v.S("text"), st, nil), form(st, nil)
		d["Rights"] = rightsOf(st)
		d["Trouble"] = s.trouble(c.WSID(), st)
		d["Recent"], err = a.DB.All("SELECT * FROM takes WHERE sheet_id=? ORDER BY id DESC LIMIT 6", h.I("id"))
		if err != nil {
			return err
		}
		return c.Render("sheet", d)
	})
	a.Member("GET /app/sheets/{id}/file.yaml", "viewer", func(c *ctx) error {
		h, err := s.sheetOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		v, err := s.shown(h)
		if n := (Row{"n": c.F("version")}).I("n"); err == nil && n > 0 {
			v, err = s.version(h.I("id"), n)
		}
		if err != nil {
			return err
		}
		return send(c, sheet.FileName(h.S("name")), "application/yaml; charset=utf-8", v.S("text"))
	})
	a.Member("GET /app/sheets/{id}/edit", "editor", func(c *ctx) error {
		h, d, err := s.top(c, "edit")
		if err != nil {
			return err
		}
		n := h.I("latest")
		if x := (Row{"n": c.F("version")}).I("n"); x > 0 {
			n = x
		}
		v, err := s.version(h.I("id"), n)
		if err != nil {
			return err
		}
		d["Text"], d["Base"], d["From"] = v.S("text"), h.I("latest"), n
		return c.Render("edit", d)
	})
	a.Member("POST /app/sheets/{id}", "editor", func(c *ctx) error {
		h, err := s.sheetOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		return s.savePage(c, h)
	})
	a.Member("POST /app/sheets/{id}/delete", "manager", func(c *ctx) error {
		h, err := s.sheetOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		if err := s.remove(h); err != nil {
			return err
		}
		c.Audit("sheet.delete", h.S("name"))
		return c.Go("/app/sheets", "The sheet, its versions and its runs are deleted.")
	})
	a.Member("GET /app/sheets/{id}/plan", "viewer", func(c *ctx) error {
		h, d, err := s.top(c, "plan")
		if err != nil {
			return err
		}
		v, err := s.shown(h)
		if err != nil {
			return err
		}
		st := known(v)
		vals := map[string]string{}
		if c.F("go") != "" {
			vals = filled(c, st)
		}
		d["Shown"], d["St"], d["Form"] = v, st, form(st, vals)
		in, err := st.Fill(vals)
		if err != nil {
			d["Missing"] = sentence(err).Error()
			in = map[string]string{}
		}
		d["Plan"] = crew.Draw(st, in, crew.Today(s.now().UTC()), s.spec(c.WSID()))
		d["Usd"] = sheet.Dollars
		return c.Render("plan", d)
	})
	a.Member("GET /app/sheets/{id}/versions", "viewer", func(c *ctx) error {
		h, d, err := s.top(c, "versions")
		if err != nil {
			return err
		}
		vs, err := a.DB.All("SELECT id,sheet_id,n,note,status,wider,user_id,decided_by,decided_at,say,created_at FROM versions WHERE sheet_id=? ORDER BY n DESC LIMIT 300", h.I("id"))
		if err != nil {
			return err
		}
		for _, v := range vs {
			v["colour"], v["colour_name"] = colour(v.I("n")), colourName(v.I("n"))
		}
		d["Versions"] = vs
		return c.Render("versions", d)
	})
	a.Member("GET /app/sheets/{id}/versions/{n}", "viewer", func(c *ctx) error {
		h, d, err := s.top(c, "versions")
		if err != nil {
			return err
		}
		v, err := s.version(h.I("id"), c.ID("n"))
		if err != nil {
			return err
		}
		n := v.I("against")
		if v.S("status") == vWaiting {
			n = h.I("current")
		}
		if x := (Row{"n": c.F("with")}).I("n"); x > 0 {
			n = x
		}
		var was Row
		if n > 0 {
			if was, err = s.version(h.I("id"), n); err != nil {
				return err
			}
		}
		cs := sheet.Compare(known(was), known(v))
		d["This"], d["Was"], d["Against"], d["Changes"], d["Widens"] = v, was, n, cs, sheet.Widens(cs)
		d["Lines"] = sheet.Lines(was.S("text"), v.S("text"))
		d["ThisColour"], d["ThisColourName"] = colour(v.I("n")), colourName(v.I("n"))
		d["All"], _ = a.DB.All("SELECT n FROM versions WHERE sheet_id=? AND n<>? ORDER BY n DESC LIMIT 300", h.I("id"), v.I("n"))
		if v.S("status") == vWaiting {
			d["May"], d["Why"] = s.mayDecide(c.WSID(), c.UID(), c.Can("manager"), v)
		}
		return c.Render("version", d)
	})
	a.Member("POST /app/sheets/{id}/versions/{n}/{what}", "editor", func(c *ctx) error {
		id, n := c.ID("id"), c.ID("n")
		here := fmt.Sprintf("/app/sheets/%d/versions/%d", id, n)
		h, err := s.sheetOf(c.WSID(), id)
		if err != nil {
			return err
		}
		switch w := c.R.PathValue("what"); w {
		case "approve", "refuse":
			if !c.Can("manager") {
				return platform.ErrForbidden
			}
			if err := s.decide(c.WSID(), c.UID(), true, id, n, (Row{"n": c.F("against")}).I("n"), w == "approve", c.F("say")); err != nil {
				return err
			}
			c.Audit("version."+w, fmt.Sprintf("%s, version %d", h.S("name"), n))
			if w == "approve" {
				return c.Go(here, fmt.Sprintf("Version %d is in force. New runs use it.", n))
			}
			return c.Go(here, fmt.Sprintf("Version %d was refused. Nothing changes.", n))
		case "again":
			v, err := s.version(id, n)
			if err != nil {
				return err
			}
			p, err := s.push(c.WSID(), c.UID(), id, h.I("latest"), v.S("text"), fmt.Sprintf("Puts version %d back", n))
			if err != nil {
				return err
			}
			c.Audit("version.back", fmt.Sprintf("%s, version %d as %d", h.S("name"), n, p.Version))
			return c.Go(fmt.Sprintf("/app/sheets/%d/versions/%d", id, p.Version), said(p))
		}
		return errGone
	})
	a.Member("GET /app/sheets/{id}/tests", "viewer", func(c *ctx) error {
		h, d, err := s.top(c, "tests")
		if err != nil {
			return err
		}
		v, err := s.shown(h)
		if n := (Row{"n": c.F("version")}).I("n"); err == nil && n > 0 {
			v, err = s.version(h.I("id"), n)
		}
		if err != nil {
			return err
		}
		if !a.Allow(fmt.Sprintf("tests:%d", c.UID()), 60, minute) {
			return userErr("That was very often. Wait a minute.")
		}
		st := known(v)
		d["Shown"], d["Tests"] = v, s.testAll(c.R.Context(), st)
		return c.Render("tests", d)
	})
	a.Member("GET /app/import", "editor", func(c *ctx) error { return c.Render("import", Row{"Title": "Take over a file"}) })
	a.Member("POST /app/import", "editor", func(c *ctx) error {
		in := textOf(c.R.FormValue("text"))
		if len(in) > maxSheet {
			return userErr("The file can have 200 kB.")
		}
		out, notes, err := sheet.Adopt(in)
		d := Row{"Title": "Take over a file", "In": in, "Out": out, "Notes": notes}
		if err != nil {
			d["Problem"] = sentence(err).Error()
		}
		return c.Render("import", d)
	})
}

func (s *service) remove(h Row) error {
	if s.a.DB.Int("SELECT COUNT(*) FROM takes WHERE sheet_id=? AND status='running'", h.I("id")) > 0 {
		return userErr("A run of this sheet is under way. Stop it first.")
	}
	_, err := s.a.DB.Run("DELETE FROM sheets WHERE id=? AND workspace_id=?", h.I("id"), h.I("workspace_id"))
	return err
}

func said(p Pushed) string {
	switch p.Status {
	case vCurrent:
		return fmt.Sprintf("Version %d is in force. It may not do more than the one before, so nobody has to approve it.", p.Version)
	case vWaiting:
		return fmt.Sprintf("Version %d may do more than the one in force. It waits until a manager or an owner approves it.", p.Version)
	}
	return fmt.Sprintf("Version %d.", p.Version)
}

// savePage stores the text of the editor. When something is wrong, the page comes back with the text.
func (s *service) savePage(c *ctx, h Row) error {
	text, note := textOf(c.R.FormValue("text")), c.F("note")
	if c.F("tidy") != "" {
		if out, _ := sheet.Format(text); out != "" {
			text = out
		}
	}
	base := (Row{"n": c.F("base")}).I("n")
	p, err := s.push(c.WSID(), c.UID(), h.I("id"), base, text, note)
	if err == nil {
		c.Audit("version.push", fmt.Sprintf("%s, version %d", p.Name, p.Version))
		if p.Status == vWaiting {
			return c.Go(fmt.Sprintf("/app/sheets/%d/versions/%d", p.Sheet, p.Version), said(p))
		}
		return c.Go(fmt.Sprintf("/app/sheets/%d", p.Sheet), said(p))
	}
	d := Row{"Title": "New sheet", "Text": text, "Ready": ready(), "Base": base, "Note": note}
	if h != nil {
		_, x, e := s.top(c, "edit")
		if e != nil {
			return e
		}
		x["Text"], x["Base"], x["Note"] = text, base, note
		d = x
	}
	if m, ok := err.(moved); ok {
		v, e := s.version(h.I("id"), m.latest)
		if e != nil {
			return e
		}
		d["Moved"], d["Lines"], d["Base"] = m.latest, sheet.Lines(v.S("text"), text), m.latest
		c.W.WriteHeader(409)
		return c.Render("edit", d)
	}
	if u, ok := err.(platform.UserError); ok {
		d["Problem"] = string(u)
		c.W.WriteHeader(422)
		return c.Render("edit", d)
	}
	return err
}

// checkNow answers the editor while somebody types.
func (s *service) checkNow(c *ctx) error {
	if !s.a.Allow(fmt.Sprintf("check:%d", c.UID()), 240, minute) {
		return c.JSON(429, Row{"error": "too often"})
	}
	text := textOf(c.R.FormValue("text"))
	if len(text) > maxSheet {
		return c.JSON(200, Row{"findings": []sheet.Finding{{Line: 1, Col: 1, Level: "error", Msg: "A sheet can have 200 kB."}}})
	}
	st, fs := sheet.Parse(text)
	if fs == nil {
		fs = []sheet.Finding{}
	}
	out := Row{"findings": fs}
	if st != nil && !sheet.Failed(fs) {
		for _, m := range s.trouble(c.WSID(), st) {
			fs = append(fs, sheet.Finding{Line: 1, Col: 1, Level: "hint", Msg: m})
		}
		var was *sheet.Sheet
		if h, err := s.sheetOf(c.WSID(), (Row{"n": c.F("sheet")}).I("n")); err == nil && h.I("current") > 0 {
			if v, err := s.version(h.I("id"), h.I("current")); err == nil {
				was = known(v)
			}
		}
		vals := map[string]string{}
		in, err := st.Fill(vals)
		if err != nil {
			in = vals
		}
		p := crew.Draw(st, in, crew.Today(s.now().UTC()), s.spec(c.WSID()))
		tidy, _ := sheet.Format(text)
		out["findings"], out["changes"], out["most"], out["tidy"] = fs, sheet.Compare(was, st), sheet.Dollars(p.Most()), tidy == text
		out["tests"] = len(st.Tests)
		if c.F("format") != "" {
			out["text"] = tidy
		}
	}
	return c.JSON(200, out)
}

// trouble lists what this workspace lacks for a sheet.
func (s *service) trouble(ws int64, st *sheet.Sheet) []string {
	out := []string{}
	have := map[string]bool{}
	for _, n := range s.paperNames(ws) {
		have[n] = true
	}
	for _, p := range st.Papers() {
		if !have[p] {
			out = append(out, fmt.Sprintf("The paper “%s” is not in this workspace.", p))
		}
	}
	for _, m := range st.Models() {
		if _, _, err := s.model(ws, m); err != nil {
			out = append(out, sentence(err).Error())
		}
	}
	return out
}

// Right is one line of the summary beside a sheet.
type Right struct{ What, Text string }

func rightsOf(st *sheet.Sheet) []Right {
	out := []Right{}
	add := func(w string, v []string, none string) {
		if len(v) == 0 {
			v = []string{none}
		}
		out = append(out, Right{w, strings.Join(v, ", ")})
	}
	ms := []string{}
	for _, m := range st.Models() {
		if m == "" {
			m = "default model"
		}
		ms = append(ms, m)
	}
	add("Asks", ms, "no model")
	add("Opens", st.Papers(), "no paper")
	hosts, saves := []string{}, []string{}
	for _, t := range st.Tasks {
		hosts = append(hosts, st.HostsOf(t)...)
		if t.Save != "" {
			saves = append(saves, t.Save)
		}
	}
	add("Reaches", unique(hosts), "no address")
	add("Saves", saves, "no file")
	if len(ms) > 0 {
		out = append(out, Right{"Costs at most", sheet.Dollars(st.Limits.Cost) + " a run"}, Right{"Asks at most", fmt.Sprintf("%d times in %d minutes", st.Limits.Requests, st.Limits.Minutes)})
	}
	return out
}

func unique(s []string) []string {
	out, seen := []string{}, map[string]bool{}
	for _, x := range s {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// send offers a file for download.
func send(c *ctx, name, kind, text string) error {
	h := c.W.Header()
	h.Set("Content-Type", kind)
	h.Set("Content-Disposition", "attachment; filename*=UTF-8''"+escapeName(name))
	h.Set("Cache-Control", "no-store")
	_, err := c.W.Write([]byte(text))
	return err
}

func escapeName(s string) string {
	var b strings.Builder
	for _, x := range []byte(s) {
		if x >= 'a' && x <= 'z' || x >= 'A' && x <= 'Z' || x >= '0' && x <= '9' || strings.IndexByte("-_.", x) >= 0 {
			b.WriteByte(x)
		} else {
			fmt.Fprintf(&b, "%%%02X", x)
		}
	}
	return b.String()
}

// harmless stops a spreadsheet from taking a cell for a formula.
func harmless(s string) string {
	t := strings.TrimLeft(s, " \t\r\n\u00a0\ufeff\u3000")
	if t != "" && strings.ContainsRune("=+-@＝＋－＠", []rune(t)[0]) || s != "" && strings.ContainsRune("\t\r", rune(s[0])) {
		if _, ok := sheet.Number(s); !ok {
			return "'" + s
		}
	}
	return s
}

func sendCSV(c *ctx, name string, rows [][]string) error {
	c.W.Header().Set("Content-Type", "text/csv; charset=utf-8")
	c.W.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w := csv.NewWriter(c.W)
	for _, r := range rows {
		for i := range r {
			r[i] = harmless(r[i])
		}
		if err := w.Write(r); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}
