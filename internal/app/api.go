package app

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/imranbru99/praisonai-alternative-source-code/internal/platform"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/sheet"
)

func apiSheet(h Row) Row {
	return Row{"id": h.I("id"), "name": h.S("name"), "version": h.I("current"), "newest": h.I("latest"), "schedule": planned(h), "webhook": h.B("hook_on"), "public_form": h.B("form_on"), "created_at": h.I("created_at"), "updated_at": h.I("updated_at")}
}

func apiTake(t Row) Row {
	return Row{"id": t.I("id"), "sheet": t.I("sheet_id"), "version": t.I("version"), "status": t.S("status"), "way": t.S("via"), "practice": t.S("practice"), "inputs": texts(t.S("inputs")), "date": t.S("day"), "result": t.S("result"), "error": t.S("error"), "task": t.S("task"), "line": t.I("line"), "requests": t.I("asked"), "cost_micros": t.I("cost"), "created_at": t.I("created_at"), "ended_at": t.I("ended_at")}
}

func body(c *ctx, into any) error {
	d := json.NewDecoder(c.R.Body)
	d.UseNumber()
	if d.Decode(into) != nil {
		return userErr("Send a JSON object.")
	}
	return nil
}

func (s *service) apiRoutes() {
	a := s.a
	give := func(c *ctx, h, v Row) error {
		o := apiSheet(h)
		o["version"], o["status"], o["text"] = v.I("n"), v.S("status"), v.S("text")
		return c.JSON(200, o)
	}
	a.API("GET /api/v1/sheets", "viewer", func(c *ctx) error {
		pg := max(1, (Row{"n": c.F("page")}).I("n"))
		hs, err := a.DB.All("SELECT * FROM sheets WHERE workspace_id=? ORDER BY id DESC LIMIT 100 OFFSET ?", c.WSID(), (pg-1)*100)
		if err != nil {
			return err
		}
		out := []Row{}
		for _, h := range hs {
			out = append(out, apiSheet(h))
		}
		return c.JSON(200, Row{"data": out, "page": pg})
	})
	a.API("GET /api/v1/sheets/named", "viewer", func(c *ctx) error {
		h, err := a.DB.One("SELECT * FROM sheets WHERE workspace_id=? AND name=?", c.WSID(), c.F("name"))
		if err != nil {
			return err
		}
		if h == nil {
			return c.JSON(404, Row{"error": "there is no sheet with this name"})
		}
		n := h.I("current")
		if c.F("latest") != "" {
			n = h.I("latest")
		}
		if n == 0 {
			return c.JSON(404, Row{"error": "no version of this sheet is in force yet. The newest one can be fetched with latest=1"})
		}
		v, err := s.version(h.I("id"), n)
		if err != nil {
			return err
		}
		return give(c, h, v)
	})
	a.API("GET /api/v1/sheets/{id}", "viewer", func(c *ctx) error {
		h, err := s.sheetOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		v, err := s.shown(h)
		if err != nil {
			return err
		}
		return give(c, h, v)
	})
	push := func(c *ctx, id int64) error {
		var in struct {
			Text string `json:"text"`
			Note string `json:"note"`
			Base int64  `json:"base"`
		}
		if err := body(c, &in); err != nil {
			return err
		}
		p, err := s.push(c.WSID(), c.UID(), id, in.Base, textOf(in.Text), in.Note)
		var m moved
		if errors.As(err, &m) {
			return c.JSON(409, Row{"error": fmt.Sprintf("the server has version %d, and this file began with version %d", m.latest, in.Base), "newest": m.latest})
		}
		if err != nil {
			return err
		}
		c.Audit("version.push", fmt.Sprintf("%s, version %d, by API", p.Name, p.Version))
		return c.JSON(201, Row{"id": p.Sheet, "name": p.Name, "version": p.Version, "status": p.Status, "changes": p.Changes})
	}
	a.API("POST /api/v1/sheets", "editor", func(c *ctx) error { return push(c, 0) })
	a.API("POST /api/v1/sheets/{id}/versions", "editor", func(c *ctx) error { return push(c, c.ID("id")) })
	a.API("POST /api/v1/check", "viewer", func(c *ctx) error {
		var in struct {
			Text string `json:"text"`
		}
		if err := body(c, &in); err != nil {
			return err
		}
		if len(in.Text) > maxSheet {
			return userErr("A sheet can have 200 kB.")
		}
		_, fs := sheet.Parse(in.Text)
		if fs == nil {
			fs = []sheet.Finding{}
		}
		return c.JSON(200, Row{"ok": !sheet.Failed(fs), "findings": fs})
	})
	a.API("POST /api/v1/sheets/{id}/runs", "editor", func(c *ctx) error {
		var in struct {
			ID     string         `json:"id"`
			Inputs map[string]any `json:"inputs"`
		}
		if err := body(c, &in); err != nil {
			return err
		}
		vals, err := given(in.Inputs)
		if err != nil {
			return err
		}
		o := Order{Sheet: c.ID("id"), User: c.UID(), Via: "api", Inputs: vals}
		if in.ID != "" {
			o.Slot = "id:" + platform.Hash(in.ID)
		}
		id, fresh, err := s.begin(c.WSID(), o)
		if err != nil {
			return err
		}
		code := 202
		if !fresh {
			code = 200
		}
		return c.JSON(code, Row{"id": id, "new": fresh})
	})
	a.API("GET /api/v1/takes", "viewer", func(c *ctx) error {
		pg := max(1, (Row{"n": c.F("page")}).I("n"))
		ts, err := a.DB.All("SELECT * FROM takes WHERE workspace_id=? ORDER BY id DESC LIMIT 50 OFFSET ?", c.WSID(), (pg-1)*50)
		if err != nil {
			return err
		}
		out := []Row{}
		for _, t := range ts {
			out = append(out, apiTake(t))
		}
		return c.JSON(200, Row{"data": out, "page": pg})
	})
	a.API("GET /api/v1/takes/{id}", "viewer", func(c *ctx) error {
		t, err := s.takeOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		o, files := apiTake(t), Row{}
		fs, err := a.DB.All("SELECT name,text FROM takefiles WHERE take_id=? ORDER BY name", t.I("id"))
		if err != nil {
			return err
		}
		for _, f := range fs {
			files[f.S("name")] = f.S("text")
		}
		o["files"] = files
		return c.JSON(200, o)
	})
	a.API("POST /api/v1/takes/{id}/stop", "editor", func(c *ctx) error {
		t, err := s.takeOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		if err := s.stop(t); err != nil {
			return err
		}
		return c.JSON(200, Row{"id": t.I("id")})
	})
	a.Public("GET /callsheet.schema.json", func(c *ctx) error {
		c.W.Header().Set("Content-Type", "application/schema+json")
		c.W.Header().Set("Access-Control-Allow-Origin", "*")
		_, err := c.W.Write(sheet.Schema())
		return err
	})
}
