package app

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/imranbru99/praisonai-alternative-source-code/examples"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/platform"
)

// Seed fills the demo with an invented harbour office. Versions and approvals go through the same functions as real work.
// Runs with agents are practice runs: their answers are written in the tests of the sheets, and the pages say so.
func Seed(a *platform.App, ws, owner int64) error {
	s := running.Load()
	if s == nil || s.a != a {
		return errors.New("the application is not set up")
	}
	s.hold.Store(true)
	defer s.hold.Store(false)
	d := newService(s.bg, a) // with a clock of its own
	return d.seed(ws, owner)
}

func (s *service) seed(ws, owner int64) error {
	a := s.a
	who := map[string]int64{"owner": owner}
	for _, r := range []string{"manager", "editor"} {
		who[r] = a.DB.Int("SELECT user_id FROM members WHERE workspace_id=? AND role=?", ws, r)
	}
	for _, p := range [][2]string{{"delays.csv", "Ships of last week and their minutes"}, {"house-style.md", "How the office writes"}, {"visitor-guide.md", "What visitors ask for"}, {"invoices.csv", "Invoices of an invented harbour office"}} {
		if err := s.paper(ws, who["editor"], p[0], p[1]); err != nil {
			return err
		}
	}
	now := s.now()
	clock := func(days, hour int) {
		s.now = func() time.Time {
			return now.Add(-time.Duration(days)*24*time.Hour + time.Duration(hour-24)*time.Minute)
		}
	}
	add := func(by string, id int64, text, note string) (Pushed, error) {
		base := a.DB.Int("SELECT latest FROM sheets WHERE id=?", id)
		return s.push(ws, who[by], id, base, text, note)
	}
	read := func(n string) string { b, _ := examples.FS.ReadFile(n); return string(b) }
	change := func(t string, pairs ...string) string {
		for i := 0; i < len(pairs); i += 2 {
			if !strings.Contains(t, pairs[i]) {
				panic("demo: not in the sheet: " + pairs[i])
			}
			t = strings.Replace(t, pairs[i], pairs[i+1], 1)
		}
		return t
	}
	yes := func(by string, p Pushed, say string) error {
		if p.Status != vWaiting {
			return nil
		}
		return s.decide(ws, who[by], true, p.Sheet, p.Version, a.DB.Int("SELECT current FROM sheets WHERE id=?", p.Sheet), true, say)
	}
	digest := read("harbour-digest.yaml")
	first := change(digest, "cost: 0.40", "cost: 0.20", "      max_words: 160\n", "      max_words: 220\n", "      numbers_from: [late, lost, style, inputs]\n", "")
	var ids [4]int64
	steps := []func() error{
		func() error {
			clock(23, 1)
			p, err := add("editor", 0, read("overdue-invoices.yaml"), "The list Jan made by hand every morning")
			ids[0] = p.Sheet
			return errors.Join(err, yes("manager", p, ""))
		},
		func() error {
			clock(20, 1)
			p, err := add("editor", 0, first, "First version")
			ids[1] = p.Sheet
			if err == nil {
				clock(20, 9)
				err = yes("manager", p, "Looks right. Let us see how long the page gets.")
			}
			return err
		},
		func() error {
			clock(16, 3)
			_, err := add("editor", ids[1], change(first, "      max_words: 220\n", "      max_words: 160\n"), "The page was too long for the notice board")
			return err
		},
		func() error {
			clock(9, 2)
			p, err := add("editor", ids[1], digest, "Every number has to come from the list, and room for a second try")
			if err == nil {
				clock(9, 12)
				err = yes("manager", p, "Fine, 40 cents a week.")
			}
			return err
		},
		func() error {
			clock(8, 2)
			p, err := add("editor", 0, read("visitor-questions.yaml"), "For the page of the harbour")
			ids[2] = p.Sheet
			return errors.Join(err, yes("manager", p, "Opens the visitor guide only. Good."))
		},
		func() error {
			clock(5, 2)
			p, err := add("manager", 0, read("notice-to-crews.yaml"), "")
			ids[3] = p.Sheet
			return errors.Join(err, yes("owner", p, ""))
		},
		func() error {
			clock(0, 4)
			_, err := add("editor", ids[1], change(digest, "cost: 0.40", "cost: 0.90", "    temperature: 0\n", "    temperature: 0\n    tools: [fetch]\n    hosts: [tides.example.org]\n    requests: 3\n", "Name every mistake", "Look at the tide table at https://tides.example.org/week as well. Name every mistake"), "The reader should compare with the tide table")
			return err
		},
	}
	for i, f := range steps {
		if err := f(); err != nil {
			return fmt.Errorf("demo step %d: %w", i+1, err)
		}
	}
	runs := []struct {
		sheet    int64
		by, test string
		in       map[string]string
		days     int
		via      string
	}{
		{ids[0], "editor", "", map[string]string{"days": "7"}, 6, "person"},
		{ids[3], "manager", "two groups", nil, 4, "practice"},
		{ids[2], "editor", "dogs", nil, 3, "practice"},
		{ids[0], "manager", "", map[string]string{"days": "14"}, 2, "person"},
		{ids[1], "editor", "a week without delays", nil, 1, "practice"},
		{ids[1], "editor", "a week with late ships", nil, 0, "practice"},
	}
	for i, r := range runs {
		clock(r.days, 10)
		id, _, err := s.begin(ws, Order{Sheet: r.sheet, User: who[r.by], Via: r.via, Practice: r.test, Inputs: r.in})
		if err != nil {
			return fmt.Errorf("demo run %d: %w", i+1, err)
		}
		if n, err := a.DB.Changed("UPDATE takes SET status='running',started_at=? WHERE id=? AND status='queued'", s.unix(), id); err != nil {
			return err
		} else if n > 0 {
			s.work(id)
		}
	}
	s.now = time.Now
	_, err := a.DB.Run("UPDATE sheets SET form_on=1,form_token=?,form_day=40,form_person=5,form_intro=? WHERE id=?", platform.Token(12), "Ask about opening times, berths, dogs or fishing. The answer comes from our visitor guide.", ids[2])
	if err == nil {
		_, err = a.DB.Run("UPDATE sheets SET sched_on=1,sched_every='weekly',sched_day=1,sched_time='06:30',sched_zone='Europe/Dublin',sched_inputs=?,sched_by=?,sched_since=? WHERE id=?", pack(map[string]string{"days": "7"}), who["manager"], s.unix(), ids[0])
	}
	return err
}
