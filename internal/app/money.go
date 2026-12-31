package app

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/imranbru99/praisonai-alternative-source-code/internal/crew"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/platform"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/sheet"
)

const maxPaper = 200000 // bytes, the same as in the form

func priceOf(in, out string) (crew.Price, bool) {
	a, ok := sheet.Number(in)
	b, ok2 := sheet.Number(out)
	if !ok || !ok2 || a.Sign() < 0 || b.Sign() < 0 {
		return crew.Price{}, false
	}
	return crew.Price{In: sheet.Micros(in), Out: sheet.Micros(out)}, true
}

// model finds a connection. An empty name is the default model of the workspace or of the server.
func (s *service) model(ws int64, name string) (crew.Spec, crew.Service, error) {
	private := s.a.Cfg.AllowPrivateNet
	if name != "" {
		r, err := s.a.DB.One("SELECT * FROM connections WHERE workspace_id=? AND name=?", ws, name)
		if err != nil {
			return crew.Spec{}, crew.Service{}, err
		}
		if r == nil {
			return crew.Spec{}, crew.Service{}, fmt.Errorf("there is no model connection “%s”", sheet.Short(name, 60))
		}
		p, ok := priceOf(r.S("price_in"), r.S("price_out"))
		if !ok {
			return crew.Spec{}, crew.Service{}, fmt.Errorf("the connection “%s” has no price", name)
		}
		return crew.Spec{Name: r.S("model"), Price: p}, crew.Service{Base: r.S("base"), Key: s.a.Open(r.S("secret")), Private: private}, nil
	}
	w, err := s.a.DB.One("SELECT w.*,p.price_in,p.price_out FROM workspaces w LEFT JOIN purses p ON p.workspace_id=w.id WHERE w.id=?", ws)
	if err != nil {
		return crew.Spec{}, crew.Service{}, err
	}
	sv, n := crew.Service{Base: w.S("llm_base"), Key: s.a.Open(w.S("llm_key")), Private: private}, w.S("llm_model")
	in, out := w.S("price_in"), w.S("price_out")
	if sv.Base == "" || n == "" {
		sv, n = crew.Service{Base: s.a.Cfg.LLMBase, Key: s.a.Cfg.LLMKey, Private: true}, s.a.Cfg.LLMModel
		if in == "" || out == "" {
			in, out = os.Getenv("LLM_PRICE_IN"), os.Getenv("LLM_PRICE_OUT")
		}
	}
	if sv.Base == "" || n == "" {
		return crew.Spec{}, crew.Service{}, errors.New("no default model is connected. An owner can add one under Settings")
	}
	p, ok := priceOf(in, out)
	if !ok {
		return crew.Spec{}, crew.Service{}, errors.New("the price of the default model is not known. A manager can enter it under Costs")
	}
	return crew.Spec{Name: n, Price: p}, sv, nil
}

func (s *service) monthNow() string { return s.now().UTC().Format("2006-01") }

func (s *service) purse(ws int64) Row {
	r, _ := s.a.DB.One("SELECT * FROM purses WHERE workspace_id=?", ws)
	if r == nil {
		r = Row{"workspace_id": ws, "month_max": int64(10e6), "price_in": "", "price_out": "", "keep_days": int64(0)}
	}
	return r
}

// take sets aside the most a request can cost. Both the question and the change are one statement, so no crowd can pass the ceiling.
func (s *service) take(ws, most int64) (func(int64), error) {
	m, lim := s.monthNow(), s.purse(ws).I("month_max")
	n, err := s.a.DB.Changed("INSERT INTO ledger(workspace_id,month,spent) SELECT ?1,?2,?3 WHERE ?3<=?4 ON CONFLICT(workspace_id,month) DO UPDATE SET spent=spent+excluded.spent WHERE spent+excluded.spent<=?4", ws, m, most, lim)
	if err != nil {
		return nil, errors.New("the ledger could not be written")
	}
	if n == 0 {
		return nil, fmt.Errorf("the next request could cost up to %s, and that could pass the %s this workspace may spend in a month. It was not sent", sheet.Dollars(most), sheet.Dollars(lim))
	}
	return func(paid int64) {
		_, _ = s.a.DB.Run("UPDATE ledger SET spent=max(0,spent+?) WHERE workspace_id=? AND month=?", paid-most, ws, m)
	}, nil
}

func (s *service) modules() error {
	a := s.a
	err := a.AddResource(&platform.Resource{
		Key: "papers", Title: "Papers", Singular: "paper", Icon: "file", Desc: "Texts and tables that sheets may open by name. A run keeps the copy it began with.", Order: "name",
		Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true, Help: "With an ending, for example delays.csv or handbook.md."},
			{Name: "about", Label: "What it is", Type: "text", List: true},
			{Name: "body", Label: "Content", Type: "textarea", Help: "Tables as CSV with the names of the columns in the first line."},
		},
		Check: func(c *ctx, r Row) error {
			n := r.S("name")
			if !sheet.PaperForm.MatchString(n) || utf8.RuneCountInString(n) > 100 {
				return userErr("The name needs an ending such as .csv, .md or .txt, and no folders.")
			}
			if a.DB.Int("SELECT COUNT(*) FROM papers WHERE workspace_id=? AND name=? AND id<>?", c.WSID(), n, r.I("id")) > 0 {
				return userErr("There already is a paper with this name.")
			}
			b := strings.ReplaceAll(r.S("body"), "\r\n", "\n")
			if !utf8.ValidString(b) || strings.ContainsRune(b, 0) {
				return userErr("The content is not text.")
			}
			r["body"] = b
			return nil
		},
		Show: func(c *ctx, r Row) error {
			d := Row{"Title": r.S("name"), "Rec": r, "Size": len(r.S("body"))}
			if low := strings.ToLower(r.S("name")); strings.HasSuffix(low, ".csv") || strings.HasSuffix(low, ".tsv") {
				if t, err := sheet.ReadTable(r.S("body")); err == nil {
					d["Rows"] = len(t.Rows)
					t.Rows = t.Rows[:min(200, len(t.Rows))]
					d["Table"] = t
				} else {
					d["Problem"] = sentence(err).Error()
				}
			}
			used := []Row{}
			hs, _ := a.DB.All("SELECT * FROM sheets WHERE workspace_id=? ORDER BY name", c.WSID())
			for _, h := range hs {
				if v, err := s.shown(h); err == nil {
					for _, p := range known(v).Papers() {
						if p == r.S("name") {
							used = append(used, h)
						}
					}
				}
			}
			d["Used"] = used
			return c.Render("paper", d)
		},
	})
	if err != nil {
		return err
	}
	if _, err := a.DB.Exec("CREATE UNIQUE INDEX IF NOT EXISTS ux_papers ON papers(workspace_id,name)"); err != nil {
		return err
	}
	a.Member("POST /app/papers/upload", "editor", func(c *ctx) error {
		f, h, err := c.R.FormFile("file")
		if errors.Is(err, http.ErrMissingFile) || errors.Is(err, http.ErrNotMultipart) {
			return userErr("Choose a file first.")
		}
		if err != nil {
			return userErr("The file could not be read. It can have 200 kB.")
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, maxPaper+1))
		if err != nil {
			return err
		}
		if len(b) > maxPaper {
			return userErr("A paper can have 200 kB.")
		}
		name := h.Filename
		if i := strings.LastIndexAny(name, `/\`); i >= 0 {
			name = name[i+1:]
		}
		if !sheet.PaperForm.MatchString(name) || utf8.RuneCountInString(name) > 100 {
			return userErr("The name of the file needs an ending such as .csv, .md or .txt.")
		}
		text := strings.ReplaceAll(strings.TrimPrefix(string(b), "\ufeff"), "\r\n", "\n")
		if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
			return userErr("The file is not UTF-8 text.")
		}
		var id int64
		err = s.all(func(t tx) error {
			if id = t.num("SELECT id FROM papers WHERE workspace_id=? AND name=?", c.WSID(), name); id > 0 {
				return t.run("UPDATE papers SET body=?,updated_at=? WHERE id=?", text, s.unix(), id)
			}
			var err error
			id, err = t.insert("papers", Row{"workspace_id": c.WSID(), "created_by": c.UID(), "name": name, "body": text, "created_at": s.unix(), "updated_at": s.unix()})
			return err
		})
		if err != nil {
			return err
		}
		c.Audit("papers.upload", name)
		return c.Go(fmt.Sprintf("/app/papers/%d", id), "Stored. Runs that are under way keep the copy they began with.")
	})
	err = a.AddResource(&platform.Resource{
		Key: "connections", Title: "Model connections", Singular: "connection", Icon: "plug", Write: "manager", Order: "name",
		Desc: "Services with an OpenAI-compatible address. A sheet names them with model: and never contains a key.",
		Fields: []platform.Field{
			{Name: "name", Label: "Name in the sheets", Type: "text", Required: true, List: true, Help: "For example small, or careful."},
			{Name: "base", Label: "Address", Type: "url", Required: true, List: true, Min: "manager", Help: "Up to /v1, without /chat/completions."},
			{Name: "model", Label: "Model", Type: "text", Required: true, List: true, Help: "The name the service gives it."},
			{Name: "secret", Label: "Key", Type: "secret", Help: "Stored encrypted and never shown again. It is dropped when the address changes."},
			{Name: "price_in", Label: "Dollars for a million tokens read", Type: "text", Required: true, List: true, Help: "For example 0.15. Write 0 for a model on your own machine."},
			{Name: "price_out", Label: "Dollars for a million tokens written", Type: "text", Required: true, List: true},
		},
		Check: func(c *ctx, r Row) error {
			n := r.S("name")
			if len([]rune(n)) > 60 || strings.ContainsAny(n, "\n\r") || clean(n, 60) != n {
				return userErr("The name can have 60 signs.")
			}
			if a.DB.Int("SELECT COUNT(*) FROM connections WHERE workspace_id=? AND name=? AND id<>?", c.WSID(), n, r.I("id")) > 0 {
				return userErr("There already is a connection with this name.")
			}
			if _, ok := priceOf(r.S("price_in"), r.S("price_out")); !ok {
				return userErr("The prices have to be amounts such as 0.15.")
			}
			r["base"] = strings.TrimRight(r.S("base"), "/")
			return nil
		},
	})
	if err != nil {
		return err
	}
	_, err = a.DB.Exec("CREATE UNIQUE INDEX IF NOT EXISTS ux_connections ON connections(workspace_id,name)")
	return err
}

func (s *service) moneyRoutes() {
	a := s.a
	a.Member("GET /app/costs", "viewer", func(c *ctx) error {
		m := s.monthNow()
		from := s.now().UTC().Format("2006-01") + "-01"
		rows, err := a.DB.All("SELECT s.id,s.name,COUNT(DISTINCT t.id) runs,SUM(CASE WHEN p.kind='request' AND p.status<>'refused' THEN 1 ELSE 0 END) asked,SUM(p.cost) cost FROM takes t JOIN sheets s ON s.id=t.sheet_id JOIN steps p ON p.take_id=t.id WHERE t.workspace_id=? AND t.practice='' AND date(t.created_at,'unixepoch')>=? GROUP BY s.id ORDER BY cost DESC,runs DESC", c.WSID(), from)
		if err != nil {
			return err
		}
		months, err := a.DB.All("SELECT month,spent FROM ledger WHERE workspace_id=? ORDER BY month DESC LIMIT 12", c.WSID())
		if err != nil {
			return err
		}
		p := s.purse(c.WSID())
		spent := a.DB.Int("SELECT spent FROM ledger WHERE workspace_id=? AND month=?", c.WSID(), m)
		_, _, e := s.model(c.WSID(), "")
		d := Row{"Usd": sheet.Dollars, "Title": "Costs", "Rows": rows, "Months": months, "P": p, "Spent": spent, "Left": max(0, p.I("month_max")-spent), "Kept": a.DB.Int("SELECT COUNT(*) FROM answers WHERE workspace_id=?", c.WSID()), "Ceiling": strings.TrimPrefix(sheet.Dollars(p.I("month_max")), "$"), "Open": a.DB.Int("SELECT COUNT(*) FROM takes WHERE workspace_id=? AND status='unsure'", c.WSID())}
		if e != nil {
			d["NoModel"] = sentence(e).Error()
		}
		return c.Render("costs", d)
	})
	a.Member("POST /app/costs", "manager", func(c *ctx) error {
		max_, in, out := c.F("month_max"), c.F("price_in"), c.F("price_out")
		x, ok := sheet.Number(max_)
		if !ok || x.Sign() < 0 || sheet.Micros(max_) > 1e12 {
			return userErr("The ceiling has to be an amount such as 25.")
		}
		if (in != "" || out != "") && !okPrice(in, out) {
			return userErr("The prices have to be amounts such as 0.15, or both empty.")
		}
		k := (Row{"n": c.F("keep_days")}).I("n")
		if k < 0 || k > 3650 {
			return userErr("Runs can be kept for up to 3,650 days.")
		}
		if _, err := a.DB.Run("INSERT INTO purses(workspace_id,month_max,price_in,price_out,keep_days) VALUES(?,?,?,?,?) ON CONFLICT(workspace_id) DO UPDATE SET month_max=excluded.month_max,price_in=excluded.price_in,price_out=excluded.price_out,keep_days=excluded.keep_days", c.WSID(), sheet.Micros(max_), in, out, k); err != nil {
			return err
		}
		c.Audit("costs.update", "ceiling $"+max_)
		return c.Go("/app/costs", "Saved.")
	})
	a.Member("POST /app/costs/forget", "manager", func(c *ctx) error {
		if _, err := a.DB.Run("DELETE FROM answers WHERE workspace_id=?", c.WSID()); err != nil {
			return err
		}
		c.Audit("costs.forget", "")
		return c.Go("/app/costs", "The kept answers are deleted.")
	})
}

func okPrice(in, out string) bool { _, ok := priceOf(in, out); return ok }
