package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/praisonai-alternative-source-code/internal/platform"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/sheet"
)

var weekdays = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}

func zone(h Row) *time.Location {
	if h.B("sched_on") {
		if l, err := time.LoadLocation(h.S("sched_zone")); err == nil {
			return l
		}
	}
	return time.UTC
}

func planned(h Row) string {
	if !h.B("sched_on") {
		return ""
	}
	at := h.S("sched_time")
	switch h.S("sched_every") {
	case "hourly":
		return "every hour at minute " + at[3:]
	case "weekly":
		return weekdays[h.I("sched_day")%7] + "s at " + at + " (" + h.S("sched_zone") + ")"
	}
	return "daily at " + at + " (" + h.S("sched_zone") + ")"
}

// slotBefore finds the last moment of a schedule that is not after now, and a name for it that stays the same
// when the clock of the server or the summer time moves.
func slotBefore(every, at string, day int, l *time.Location, now time.Time) (time.Time, string) {
	hh, _ := strconv.Atoi(at[:2])
	mm, _ := strconv.Atoi(at[3:])
	n := now.In(l)
	if every == "hourly" {
		t := now.UTC().Truncate(time.Minute)
		for t.In(l).Minute() != mm {
			t = t.Add(-time.Minute)
		}
		return t, t.Format("2006-01-02T15:04Z")
	}
	for i := 0; i < 9; i++ {
		d := time.Date(n.Year(), n.Month(), n.Day()-i, hh, mm, 0, 0, l)
		date := time.Date(n.Year(), n.Month(), n.Day()-i, 0, 0, 0, 0, time.UTC)
		if d.After(now) || every == "weekly" && int(date.Weekday()) != day {
			continue
		}
		return d, date.Format("2006-01-02") + "T" + at
	}
	return time.Time{}, ""
}

// stillManager says whether somebody who set up a start may still do so.
func (s *service) stillManager(ws, uid int64) (bool, error) {
	n, err := s.a.DB.One("SELECT m.role FROM members m JOIN users u ON u.id=m.user_id AND u.status='active' WHERE m.workspace_id=? AND m.user_id=?", ws, uid)
	return n.S("role") == "manager" || n.S("role") == "owner", err
}

// due starts what the schedules ask for. A moment that was missed is made up for only for a short while.
func (s *service) due() {
	hs, err := s.a.DB.All("SELECT s.* FROM sheets s JOIN workspaces w ON w.id=s.workspace_id AND w.status='active' WHERE sched_on=1")
	if err != nil {
		return
	}
	for _, h := range hs {
		id, ws, by := h.I("id"), h.I("workspace_id"), h.I("sched_by")
		ok, err := s.stillManager(ws, by)
		if err != nil {
			continue
		}
		if !ok {
			if n, _ := s.a.DB.Changed("UPDATE sheets SET sched_on=0 WHERE id=? AND sched_on=1", id); n > 0 {
				s.a.NotifyWorkspace(ws, "manager", "The schedule of “"+sheet.Short(h.S("name"), 60)+"” ended, because the person who set it may no longer do so", fmt.Sprintf("/app/sheets/%d/starts", id))
			}
			continue
		}
		at, slot := slotBefore(h.S("sched_every"), h.S("sched_time"), int(h.I("sched_day")), zone(h), s.now())
		late := 3 * time.Hour
		if h.S("sched_every") == "hourly" {
			late = 30 * time.Minute
		}
		if slot == "" || at.Unix() < h.I("sched_since") || s.now().Sub(at) > late {
			continue
		}
		if s.a.DB.Int("SELECT COUNT(*) FROM takes WHERE sheet_id=? AND via='schedule' AND slot=?", id, slot) > 0 {
			continue
		}
		if _, _, err := s.begin(ws, Order{Sheet: id, User: by, Via: "schedule", Slot: slot, Inputs: texts(h.S("sched_inputs"))}); err != nil && s.a.Allow(fmt.Sprintf("sched-fail:%d:%s", id, slot), 1, 4*time.Hour) {
			s.a.Notify(by, "“"+sheet.Short(h.S("name"), 60)+"” could not begin on schedule: "+sheet.Short(err.Error(), 160), fmt.Sprintf("/app/sheets/%d/starts", id))
		}
	}
}

func sign(secret, t string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(t + "."))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// signed checks the header t=…,v1=… of a webhook.
func (s *service) signed(secret, head string, body []byte) bool {
	t, sigs := "", []string{}
	for _, p := range strings.Split(head, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
		switch k {
		case "t":
			t = v
		case "v1":
			sigs = append(sigs, v)
		}
	}
	n, err := strconv.ParseInt(t, 10, 64)
	if err != nil || secret == "" {
		return false
	}
	if d := s.unix() - n; d > 300 || d < -300 {
		return false
	}
	want := sign(secret, t, body)
	return slices.ContainsFunc(sigs, func(x string) bool { return hmac.Equal([]byte(x), []byte(want)) })
}

// given reads inputs from JSON. Numbers and yes-no may come as such.
func given(raw map[string]any) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range raw {
		switch x := v.(type) {
		case nil:
		case string:
			out[k] = x
		case json.Number:
			out[k] = x.String()
		case bool:
			out[k] = map[bool]string{true: "yes", false: "no"}[x]
		case []any:
			ls := []string{}
			for _, y := range x {
				t, ok := y.(string)
				if !ok {
					return nil, userErr("The list “%s” may only have texts.", sheet.Short(k, 40))
				}
				ls = append(ls, t)
			}
			out[k] = strings.Join(ls, "\n")
		default:
			return nil, userErr("“%s” has to be a text, a number, true, false or a list of texts.", sheet.Short(k, 40))
		}
	}
	return out, nil
}

func (s *service) startRoutes() {
	a := s.a
	a.Member("GET /app/sheets/{id}/starts", "viewer", func(c *ctx) error {
		h, d, err := s.top(c, "starts")
		if err != nil {
			return err
		}
		v, err := s.shown(h)
		if err != nil {
			return err
		}
		st := known(v)
		d["St"], d["Form"], d["Days"], d["When"] = st, form(st, texts(h.S("sched_inputs"))), weekdays, planned(h)
		d["FormURL"], d["HookURL"] = a.Cfg.BaseURL+"/p/"+h.S("form_token"), a.Cfg.BaseURL+"/webhooks/start/"+h.S("hook_token")
		d["Edit"] = c.Can("manager")
		if !c.Can("editor") {
			d["HookURL"] = ""
		}
		return c.Render("starts", d)
	})
	a.Member("POST /app/sheets/{id}/starts/{what}", "manager", func(c *ctx) error {
		h, err := s.sheetOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		id := h.I("id")
		here, on := fmt.Sprintf("/app/sheets/%d/starts", id), c.F("on") != ""
		if on && h.I("current") == 0 {
			return userErr("No version is in force yet. Approve one first.")
		}
		v, err := s.shown(h)
		if err != nil {
			return err
		}
		st := known(v)
		what := c.R.PathValue("what")
		c.Audit("starts."+what, h.S("name")+": "+onOff(on))
		switch what {
		case "schedule":
			if !on {
				_, err := a.DB.Run("UPDATE sheets SET sched_on=0 WHERE id=?", id)
				if err != nil {
					return err
				}
				return c.Go(here, "The schedule is off.")
			}
			every, at, z := c.F("every"), c.F("time"), c.F("zone")
			if !slices.Contains([]string{"hourly", "daily", "weekly"}, every) {
				return userErr("Choose hourly, daily or weekly.")
			}
			if _, err := time.Parse("15:04", at); err != nil || len(at) != 5 {
				return userErr("The time has to be like 07:30.")
			}
			if _, err := time.LoadLocation(z); err != nil || z == "" || z == "Local" {
				return userErr("The time zone is not known. Write it like Europe/Rome or UTC.")
			}
			in := filled(c, st)
			if _, err := st.Fill(in); err != nil {
				return sentence(err)
			}
			day := (Row{"n": c.F("day")}).I("n")
			if day < 0 || day > 6 {
				day = 1
			}
			if _, err := a.DB.Run("UPDATE sheets SET sched_on=1,sched_every=?,sched_time=?,sched_day=?,sched_zone=?,sched_inputs=?,sched_by=?,sched_since=? WHERE id=?", every, at, day, z, pack(in), c.UID(), s.unix(), id); err != nil {
				return err
			}
			return c.Go(here, "The schedule is on. It begins with the next moment that fits.")
		case "webhook":
			if !on {
				_, err := a.DB.Run("UPDATE sheets SET hook_on=0,hook_token='',hook_secret='' WHERE id=?", id)
				if err != nil {
					return err
				}
				return c.Go(here, "The webhook is off. Its address and its secret are deleted.")
			}
			tok, sec := platform.Token(20), "whsec_"+platform.Token(24)
			if _, err := a.DB.Run("UPDATE sheets SET hook_on=1,hook_token=?,hook_secret=?,hook_by=? WHERE id=?", tok, a.Seal(sec), c.UID(), id); err != nil {
				return err
			}
			c.R.SetPathValue("id", fmt.Sprint(id))
			_, d, err := s.top(c, "starts")
			if err != nil {
				return err
			}
			d["Secret"], d["HookURL"] = sec, a.Cfg.BaseURL+"/webhooks/start/"+tok
			c.W.Header().Set("Cache-Control", "no-store")
			return c.Render("secret", d)
		case "form":
			if !on {
				_, err := a.DB.Run("UPDATE sheets SET form_on=0,form_token='' WHERE id=?", id)
				if err != nil {
					return err
				}
				return c.Go(here, "The public form is off, and its address no longer works.")
			}
			day, one := (Row{"n": c.F("form_day")}).I("n"), (Row{"n": c.F("form_person")}).I("n")
			if day < 1 || day > 5000 || one < 1 || one > 100 {
				return userErr("The form needs 1 to 5,000 runs a day and 1 to 100 for one visitor in an hour.")
			}
			tok := h.S("form_token")
			if tok == "" {
				tok = platform.Token(12)
			}
			if _, err := a.DB.Run("UPDATE sheets SET form_on=1,form_token=?,form_day=?,form_person=?,form_intro=? WHERE id=?", tok, day, one, clean(c.F("form_intro"), 600), id); err != nil {
				return err
			}
			return c.Go(here, "The public form is on.")
		}
		return errGone
	})
	a.Public("POST /webhooks/start/{token}", func(c *ctx) error {
		if !a.Allow("hook:"+c.IP(), 60, minute) {
			return c.JSON(429, Row{"error": "too often"})
		}
		raw, err := io.ReadAll(io.LimitReader(c.R.Body, 1<<20))
		if err != nil {
			return c.JSON(400, Row{"error": "the body could not be read"})
		}
		h, err := a.DB.One("SELECT s.* FROM sheets s JOIN workspaces w ON w.id=s.workspace_id AND w.status='active' WHERE hook_on=1 AND hook_token<>'' AND hook_token=?", c.R.PathValue("token"))
		// one answer for a wrong address and a wrong signature
		if err != nil || h == nil || !s.signed(a.Open(h.S("hook_secret")), c.R.Header.Get("Callsheet-Signature"), raw) {
			return c.JSON(401, Row{"error": "the address or the signature is wrong, or the time in it is more than five minutes away"})
		}
		if ok, err := s.stillManager(h.I("workspace_id"), h.I("hook_by")); err != nil || !ok {
			if err == nil && a.Allow(fmt.Sprintf("hook-left:%d", h.I("id")), 1, 24*time.Hour) {
				a.NotifyWorkspace(h.I("workspace_id"), "manager", "The webhook of “"+sheet.Short(h.S("name"), 60)+"” no longer works, because the person who turned it on may no longer do so", fmt.Sprintf("/app/sheets/%d/starts", h.I("id")))
			}
			return c.JSON(403, Row{"error": "the person who turned this webhook on may no longer do so"})
		}
		var in struct {
			ID     string         `json:"id"`
			Inputs map[string]any `json:"inputs"`
		}
		d := json.NewDecoder(strings.NewReader(string(raw)))
		d.UseNumber()
		if d.Decode(&in) != nil {
			return c.JSON(422, Row{"error": "Send a JSON object with inputs."})
		}
		vals, err := given(in.Inputs)
		if err != nil {
			return c.JSON(422, Row{"error": err.Error()})
		}
		slot := "id:" + platform.Hash(in.ID)
		if in.ID == "" {
			slot = "body:" + platform.Hash(c.R.Header.Get("Callsheet-Signature")+string(raw))
			if t, _, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(c.R.Header.Get("Callsheet-Signature")), "t="), ","); ok {
				slot = "body:" + platform.Hash(t+"."+string(raw)) // however the header is written
			}
		}
		id, fresh, err := s.begin(h.I("workspace_id"), Order{Sheet: h.I("id"), User: h.I("hook_by"), Via: "webhook", Slot: slot, Inputs: vals})
		if err != nil {
			if u, ok := err.(platform.UserError); ok {
				return c.JSON(422, Row{"error": string(u)})
			}
			return c.JSON(500, Row{"error": "internal error"})
		}
		code := 202
		if !fresh {
			code = 200
		}
		return c.JSON(code, Row{"id": id, "new": fresh})
	})
	open := func(c *ctx) (Row, *sheet.Sheet, error) {
		h, err := a.DB.One("SELECT s.* FROM sheets s JOIN workspaces w ON w.id=s.workspace_id AND w.status='active' WHERE form_on=1 AND form_token<>'' AND form_token=? AND current>0", c.R.PathValue("token"))
		if err != nil || h == nil {
			return nil, nil, errGoneOr(err)
		}
		v, err := s.version(h.I("id"), h.I("current"))
		return h, known(v), err
	}
	page := func(c *ctx, h Row, st *sheet.Sheet, vals map[string]string, problem string) error {
		c.W.Header().Set("Cache-Control", "no-store")
		c.W.Header().Set("X-Robots-Tag", "noindex")
		return c.Render("form", Row{"Title": h.S("name"), "Intro": h.S("form_intro"), "Token": h.S("form_token"), "Form": form(st, vals), "Problem": problem, "Once": platform.Token(12)})
	}
	a.Public("GET /p/{token}", func(c *ctx) error {
		h, st, err := open(c)
		if err != nil {
			return err
		}
		return page(c, h, st, nil, "")
	})
	a.Public("POST /p/{token}", func(c *ctx) error {
		h, st, err := open(c)
		if err != nil {
			return err
		}
		in := filled(c, st)
		if c.F("website") != "" { // people do not see this field
			return page(c, h, st, in, "This did not work.")
		}
		if _, err := st.Fill(in); err != nil {
			c.W.WriteHeader(422)
			return page(c, h, st, in, sentence(err).Error())
		}
		if !a.Allow(fmt.Sprintf("form:%d:%s", h.I("id"), c.IP()), int(h.I("form_person")), time.Hour) {
			c.W.WriteHeader(429)
			return page(c, h, st, in, "You have asked several times within the hour. Please try again later.")
		}
		if x := s.now().UTC().Format("2006-01-02"); !a.Allow(fmt.Sprintf("formday:%d:%s", h.I("id"), x), int(h.I("form_day")), 24*time.Hour) || a.DB.Int("SELECT COUNT(*) FROM takes WHERE sheet_id=? AND via='form' AND created_at>?", h.I("id"), s.unix()-86400) >= h.I("form_day") {
			c.W.WriteHeader(429)
			return page(c, h, st, in, "This form has taken all it can for today. Please come back tomorrow.")
		}
		tok := platform.Token(20)
		slot := "once:" + platform.Hash(c.F("once")+" "+c.IP()) // a second click on the same form
		if c.F("once") == "" {
			slot = "once:" + tok
		}
		id, fresh, err := s.begin(h.I("workspace_id"), Order{Sheet: h.I("id"), Via: "form", Inputs: in, Slot: slot, Token: tok})
		if err != nil || id == 0 {
			// what is missing inside is nothing for strangers
			c.W.WriteHeader(503)
			return page(c, h, st, in, "This form cannot take anything at the moment.")
		}
		if !fresh {
			t, err := a.DB.One("SELECT token FROM takes WHERE id=?", id)
			if err != nil {
				return err
			}
			tok = t.S("token")
		}
		return c.Go("/p/"+h.S("form_token")+"/"+tok, "")
	})
	a.Public("GET /p/{token}/{take}", func(c *ctx) error {
		h, _, err := open(c)
		if err != nil {
			return err
		}
		t, err := a.DB.One("SELECT * FROM takes WHERE sheet_id=? AND via='form' AND token<>'' AND token=?", h.I("id"), c.R.PathValue("take"))
		if err != nil || t == nil {
			return errGoneOr(err)
		}
		c.W.Header().Set("Cache-Control", "no-store")
		c.W.Header().Set("X-Robots-Tag", "noindex")
		c.W.Header().Set("Referrer-Policy", "no-referrer")
		d := Row{"Title": h.S("name"), "Token": h.S("form_token"), "Result": t.S("result"), "State": t.S("status"), "Wait": t.S("status") == "queued" || t.S("status") == "running"}
		if t.B("is_table") {
			d["Table"], _ = sheet.ReadTable(t.S("result"))
		}
		return c.Render("answer", d)
	})
}
