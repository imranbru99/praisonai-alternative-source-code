package app

import (
	"github.com/imranbru99/praisonai-alternative-source-code/examples"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/sheet"
)

const blank = `sheet: My first sheet
about: What it is for, in one sentence.

inputs:
  topic:
    ask: What is it about?

limits:
  cost: 0.10

agents:
  writer:
    role: Writes short and clear texts
    goal: A text that somebody understands in a minute

tasks:
  draft:
    agent: writer
    do: |
      Write three sentences about this topic:
      {{ inputs.topic }}
    expect:
      max_words: 80
    tries: 2

tests:
  a short answer:
    inputs:
      topic: tides
    answers:
      draft: The tide comes in twice a day. It turns after six hours. Look at the table before you leave.
    expect:
      draft: {contains: [twice]}
`

// Ready is a sheet to begin with.
type Ready struct{ File, Name, About, Text string }

func ready() []Ready {
	out := []Ready{}
	for _, n := range []string{"overdue-invoices.yaml", "harbour-digest.yaml", "visitor-questions.yaml", "notice-to-crews.yaml"} {
		b, _ := examples.FS.ReadFile(n)
		s, _ := sheet.Parse(string(b))
		out = append(out, Ready{n, s.Name, s.About, string(b)})
	}
	return out
}

func (s *service) overview(c *ctx) (string, Row, error) {
	a, ws := s.a, c.WSID()
	d := Row{"Title": "Overview", "Name": s.people(ws)}
	var err error
	if d["Waiting"], err = a.DB.All("SELECT v.*,s.name,s.current FROM versions v JOIN sheets s ON s.id=v.sheet_id WHERE s.workspace_id=? AND v.status='waiting' ORDER BY v.id DESC LIMIT 20", ws); err != nil {
		return "", nil, err
	}
	if d["Unsure"], err = a.DB.All("SELECT t.*,s.name FROM takes t JOIN sheets s ON s.id=t.sheet_id WHERE t.workspace_id=? AND t.status='unsure' ORDER BY t.id DESC LIMIT 20", ws); err != nil {
		return "", nil, err
	}
	if d["Recent"], err = a.DB.All("SELECT t.*,s.name FROM takes t JOIN sheets s ON s.id=t.sheet_id WHERE t.workspace_id=? ORDER BY t.id DESC LIMIT 8", ws); err != nil {
		return "", nil, err
	}
	hs, err := a.DB.All("SELECT * FROM sheets WHERE workspace_id=? ORDER BY updated_at DESC,id DESC LIMIT 12", ws)
	if err != nil {
		return "", nil, err
	}
	next := []Row{}
	for _, h := range hs {
		v, err := s.shown(h)
		if err != nil {
			return "", nil, err
		}
		h["about"], h["colour"], h["colour_name"], h["when"] = known(v).About, colour(v.I("n")), colourName(v.I("n")), planned(h)
		if h.B("sched_on") {
			next = append(next, h)
		}
	}
	p := s.purse(ws)
	spent := a.DB.Int("SELECT spent FROM ledger WHERE workspace_id=? AND month=?", ws, s.monthNow())
	d["Sheets"], d["Next"], d["Spent"], d["Max"] = hs, next, sheet.Dollars(spent), sheet.Dollars(p.I("month_max"))
	d["SpentN"], d["MaxN"] = spent, p.I("month_max")
	return "dashboard", d, nil
}

// starter gives a new workspace one sheet that works without a model, with its paper.
func (s *service) starter(ws, owner int64) error {
	if err := s.paper(ws, owner, "invoices.csv", "Invoices of an invented harbour office"); err != nil {
		return err
	}
	b, err := examples.FS.ReadFile("overdue-invoices.yaml")
	if err != nil {
		return err
	}
	p, err := s.push(ws, owner, 0, 0, string(b), "An example that needs no model")
	if err != nil {
		return err
	}
	if p.Status == vWaiting {
		_, err = s.a.DB.Run("UPDATE versions SET status=?,decided_by=?,decided_at=?,say='Came with the workspace' WHERE sheet_id=? AND n=1", vCurrent, owner, s.unix(), p.Sheet)
		if err == nil {
			_, err = s.a.DB.Run("UPDATE sheets SET current=1 WHERE id=?", p.Sheet)
		}
	}
	return err
}

func (s *service) paper(ws, by int64, name, about string) error {
	b, err := examples.FS.ReadFile(name)
	if err != nil {
		return err
	}
	_, err = s.a.DB.Insert("papers", Row{"workspace_id": ws, "created_by": by, "name": name, "about": about, "body": string(b), "created_at": s.unix(), "updated_at": s.unix()})
	return err
}

// Part is a group of names on the page about the file.
type Part struct {
	Where string
	Keys  []sheet.Key
}

func (s *service) filePage(c *ctx) error {
	ps := []Part{}
	for _, p := range [][2]string{{"sheet", "The top of the file"}, {"input", "inputs: NAME:"}, {"limits", "limits:"}, {"agent", "agents: NAME:"}, {"task", "tasks: NAME:"}, {"repeat", "tasks: NAME: repeat:"}, {"expect", "tasks: NAME: expect:"}, {"test", "tests: NAME:"}, {"outcome", "tests: NAME: expect: TASK:"}} {
		ps = append(ps, Part{p[1], sheet.Keys[p[0]]})
	}
	return c.Render("file", Row{"Title": "The file", "Parts": ps, "Tools": sheet.Tools})
}
