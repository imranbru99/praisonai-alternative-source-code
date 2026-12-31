package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imranbru99/praisonai-alternative-source-code/internal/crew"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/platform"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/sheet"
	"github.com/imranbru99/praisonai-alternative-source-code/web"
)

type bench struct {
	t             *testing.T
	s             *service
	ws            int64
	ann, ben, cid int64 // owner, manager, editor
	clock         atomic.Int64
	calls         atomic.Int64
	mu            sync.Mutex
	reply         func(r *http.Request, body string) (int, string)
	dir, url      string
	stop          context.CancelFunc
}

func newBench(t *testing.T) *bench {
	t.Setenv("LLM_PRICE_IN", "1")
	t.Setenv("LLM_PRICE_OUT", "2")
	b := &bench{t: t, dir: t.TempDir()}
	b.clock.Store(1772445600) // 2 March 2026, 10:00 UTC
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.calls.Add(1)
		var in json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&in)
		b.mu.Lock()
		f := b.reply
		b.mu.Unlock()
		code, out := 200, "fine"
		if f != nil {
			code, out = f(r, string(in))
		}
		if code != 200 {
			http.Error(w, "secret detail sk-123", code)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": out}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 10}})
	}))
	t.Cleanup(fake.Close)
	b.url = fake.URL
	b.open()
	t.Cleanup(func() { b.stop(); b.s.crews.Wait(); _ = b.s.a.DB.Close() })
	return b
}

func (b *bench) open() {
	a, err := platform.New(platform.Config{DataDir: b.dir, Secret: "x", LLMBase: b.url, LLMModel: "fake", BaseURL: "http://x"}, Brand, web.FS)
	b.ok(err)
	bg, stop := context.WithCancel(context.Background())
	b.stop = stop
	b.s = newService(bg, a)
	b.s.now = func() time.Time { return time.Unix(b.clock.Load(), 0) }
	b.ok(b.s.prepare())
	if b.ws == 0 {
		a.Starter = nil
		b.ann, _ = a.CreateUser("Ann", "ann@x.test", "password-1", "user")
		b.ben, _ = a.CreateUser("Ben", "ben@x.test", "password-1", "user")
		b.cid, _ = a.CreateUser("Cid", "cid@x.test", "password-1", "user")
		b.ws, err = a.CreateWorkspace("W", b.ann)
		b.ok(err)
		b.ok(a.AddMember(b.ws, b.ben, "manager"))
		b.ok(a.AddMember(b.ws, b.cid, "editor"))
		_, err = a.DB.Run("UPDATE workspaces SET plan='large' WHERE id=?", b.ws)
		b.ok(err)
	}
}

func (b *bench) ok(err error) {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) refused(err error, part string) {
	b.t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) {
		b.t.Fatalf("got %v, want an error with %q", err, part)
	}
}

func (b *bench) want(got, want any) {
	b.t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		b.t.Fatalf("got %v, want %v", got, want)
	}
}

// put pushes a sheet and approves it when it has to wait.
func (b *bench) put(text string) int64 {
	b.t.Helper()
	p, err := b.s.push(b.ws, b.cid, 0, 0, text, "")
	b.ok(err)
	if p.Status == vWaiting {
		b.ok(b.s.decide(b.ws, b.ben, true, p.Sheet, 1, 0, true, ""))
	}
	return p.Sheet
}

func (b *bench) take(id int64) Row {
	b.t.Helper()
	r, err := b.s.a.DB.One("SELECT * FROM takes WHERE id=?", id)
	b.ok(err)
	return r
}

// run lets everything in the queue come to its end.
func (b *bench) run() {
	b.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		for b.s.next() {
		}
		if b.s.a.DB.Int("SELECT COUNT(*) FROM takes WHERE status IN('queued','running')") == 0 {
			b.s.crews.Wait()
			return
		}
	}
	b.t.Fatal("the runs do not end")
}

const one = `sheet: One
limits:
  cost: 0.50
  requests: 10
agents:
  a:
    role: r
    goal: g
    answer_tokens: 100
tasks:
  first:
    agent: a
    do: Say something
  second:
    agent: a
    do: Say more about {{ tasks.first.result }}
`

func TestVersionsAndRights(t *testing.T) {
	b := newBench(t)
	p, err := b.s.push(b.ws, b.cid, 0, 0, one, "x")
	b.ok(err)
	b.want(p.Status, vWaiting)
	_, _, err = b.s.begin(b.ws, Order{Sheet: p.Sheet, User: b.cid, Via: "person"})
	b.refused(err, "No version")
	b.refused(b.s.decide(b.ws, b.cid, false, p.Sheet, 1, 0, true, ""), "manager")
	b.ok(b.s.decide(b.ws, b.ben, true, p.Sheet, 1, 0, true, "ok"))
	b.refused(b.s.decide(b.ws, b.ben, true, p.Sheet, 1, 1, true, ""), "no longer waits")

	// narrower counts at once
	q, err := b.s.push(b.ws, b.cid, p.Sheet, 1, strings.Replace(one, "0.50", "0.40", 1), "")
	b.ok(err)
	b.want(q.Status, vCurrent)
	// somebody who does not know of version 2
	_, err = b.s.push(b.ws, b.ben, p.Sheet, 1, one, "")
	if m, ok := err.(moved); !ok || m.latest != 2 {
		t.Fatal(err)
	}
	// wider waits, and nobody approves an own version while another manager is there
	w, err := b.s.push(b.ws, b.ben, p.Sheet, 2, strings.Replace(one, "0.50", "0.90", 1), "")
	b.ok(err)
	b.want(w.Status, vWaiting)
	b.refused(b.s.decide(b.ws, b.ben, true, p.Sheet, 3, 2, true, ""), "You wrote")
	b.want(b.s.a.DB.Int("SELECT current FROM sheets WHERE id=?", p.Sheet), 2)
	// the comparison has to be with the version in force
	b.refused(b.s.decide(b.ws, b.ann, true, p.Sheet, 3, 1, true, ""), "came into force")
	b.ok(b.s.decide(b.ws, b.ann, true, p.Sheet, 3, 2, false, "too much"))
	b.want(b.s.a.DB.Int("SELECT current FROM sheets WHERE id=?", p.Sheet), 2)
	// a waiting version is replaced by a newer one
	_, err = b.s.push(b.ws, b.cid, p.Sheet, 3, strings.Replace(one, "0.50", "0.80", 1), "")
	b.ok(err)
	_, err = b.s.push(b.ws, b.cid, p.Sheet, 4, strings.Replace(one, "0.50", "0.30", 1), "")
	b.ok(err)
	b.refused(b.s.decide(b.ws, b.ann, true, p.Sheet, 4, 5, true, ""), "no longer waits")
	// the same text again is no new version
	r, err := b.s.push(b.ws, b.cid, p.Sheet, 5, strings.Replace(one, "0.50", "0.30", 1), "")
	b.ok(err)
	b.want(r.Version, 5)
	// one alone may approve what they wrote
	_, err = b.s.a.DB.Run("DELETE FROM members WHERE workspace_id=? AND user_id<>?", b.ws, b.ann)
	b.ok(err)
	_, err = b.s.push(b.ws, b.ann, p.Sheet, 5, one, "")
	b.ok(err)
	b.ok(b.s.decide(b.ws, b.ann, true, p.Sheet, 6, 5, true, ""))
	_, err = b.s.push(b.ws, b.ann, 0, 0, one, "")
	b.refused(err, "already is a sheet")
	_, err = b.s.push(b.ws, b.ann, 0, 0, "sheet: K\ntasks:\n  a:\n    text: sk-proj-abcdefghijklmnopqrstuvwxyz0123456789ABCD\n", "")
	if err == nil {
		t.Fatal("a key was stored")
	}
}

func TestPushTogether(t *testing.T) {
	b := newBench(t)
	id := b.put(one)
	var won, lost atomic.Int64
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := b.s.push(b.ws, b.cid, id, 1, strings.Replace(one, "0.50", fmt.Sprintf("0.%d", 20+i), 1), "")
			if _, ok := err.(moved); ok {
				lost.Add(1)
			} else if err == nil {
				won.Add(1)
			} else {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	b.want(won.Load(), 1)
	b.want(lost.Load(), 11)
}

func TestRunKeepsItsVersionAndItsPapers(t *testing.T) {
	b := newBench(t)
	text := "sheet: P\nlimits: {cost: 0.5}\nagents:\n  a: {role: r, goal: g}\ntasks:\n  wait:\n    agent: a\n    do: x\n  p:\n    use: read_text\n    after: [wait]\n    with: {paper: p.md}\n  q:\n    text: old {{ tasks.p.result }}\n"
	_, err := b.s.a.DB.Insert("papers", Row{"workspace_id": b.ws, "created_by": b.ann, "name": "p.md", "body": "first", "created_at": 1, "updated_at": 1})
	b.ok(err)
	id := b.put(text)
	in, free := make(chan bool, 1), make(chan bool)
	b.reply = func(*http.Request, string) (int, string) { in <- true; <-free; return 200, "ok" }
	n, _, err := b.s.begin(b.ws, Order{Sheet: id, User: b.cid, Via: "person"})
	b.ok(err)
	b.s.next()
	<-in
	_, err = b.s.a.DB.Run("UPDATE papers SET body='second'")
	b.ok(err)
	p, err := b.s.push(b.ws, b.cid, id, 1, strings.Replace(text, "old", "new", 1), "")
	b.ok(err)
	b.want(p.Status, vCurrent)
	close(free)
	b.run()
	b.want(b.take(n).S("result"), "old first")
	b.want(b.take(n).I("version"), 1)
	b.reply = nil
	n, _, err = b.s.begin(b.ws, Order{Sheet: id, User: b.cid, Via: "person"})
	b.ok(err)
	b.run()
	b.want(b.take(n).S("result"), "new second")
}

func TestCeilingUnderCrowd(t *testing.T) {
	b := newBench(t)
	var wg sync.WaitGroup
	var got atomic.Int64
	_, err := b.s.a.DB.Run("INSERT INTO purses(workspace_id,month_max) VALUES(?,1000)", b.ws)
	b.ok(err)
	for range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if settle, err := b.s.take(b.ws, 90); err == nil {
				got.Add(1)
				settle(90)
			}
		}()
	}
	wg.Wait()
	b.want(got.Load(), 11)
	b.want(b.s.a.DB.Int("SELECT spent FROM ledger WHERE workspace_id=?", b.ws), 990)
	settle, err := b.s.take(b.ws, 10)
	b.ok(err)
	settle(3)
	b.want(b.s.a.DB.Int("SELECT spent FROM ledger WHERE workspace_id=?", b.ws), 993)
	// an answer that arrives in the next month is settled in its own
	settle, err = b.s.take(b.ws, 7)
	b.ok(err)
	b.clock.Add(31 * 86400)
	settle(1)
	b.want(b.s.a.DB.Int("SELECT spent FROM ledger WHERE month='2026-03'"), 994)
	_, err = b.s.take(b.ws, 1001)
	b.refused(err, "may spend in a month")
	// in whole runs
	st, _ := sheet.Parse(one)
	_, err = b.s.a.DB.Run("UPDATE purses SET month_max=?", crew.Draw(st, nil, "2026-04-02", b.s.spec(b.ws)).Stages[0][0].Cost)
	b.ok(err)
	b.reply = func(*http.Request, string) (int, string) { return 200, strings.Repeat("long ", 100) }
	id := b.put(one)
	n, _, err := b.s.begin(b.ws, Order{Sheet: id, User: b.cid, Via: "person"})
	b.ok(err)
	b.run()
	b.want(b.take(n).S("status"), "failed")
	b.want(b.calls.Load(), 1)
	if !strings.Contains(b.take(n).S("error"), "was not sent") {
		t.Fatal(b.take(n).S("error"))
	}
	// with a higher ceiling it goes on and does not ask again for what it has
	_, err = b.s.a.DB.Run("UPDATE purses SET month_max=1000000")
	b.ok(err)
	b.ok(b.s.resume(b.take(n), false))
	b.run()
	b.want(b.take(n).S("status"), "done")
	b.want(b.calls.Load(), 2)
	b.want(b.take(n).I("cost"), 240) // two times 100 read at one, 10 written at two
}

func TestManyRunsAtOnce(t *testing.T) {
	b := newBench(t)
	id := b.put(one)
	var now, most atomic.Int64
	b.reply = func(*http.Request, string) (int, string) {
		n := now.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(4 * time.Millisecond)
		now.Add(-1)
		return 200, "ok"
	}
	for range 14 {
		_, _, err := b.s.begin(b.ws, Order{Sheet: id, User: b.cid, Via: "person"})
		b.ok(err)
	}
	b.run()
	b.want(b.s.a.DB.Int("SELECT COUNT(*) FROM takes WHERE status='done'"), 14)
	b.want(b.calls.Load(), 28)
	if most.Load() > perWS {
		t.Fatal("too many at once: ", most.Load())
	}
	b.want(b.s.a.DB.Int("SELECT spent FROM ledger"), 14*240)
	b.want(b.s.a.DB.Int("SELECT SUM(cost) FROM takes"), 14*240)
}

func TestRestartWhileARequestIsOut(t *testing.T) {
	b := newBench(t)
	id := b.put(one)
	in, free := make(chan bool, 1), make(chan bool)
	b.reply = func(_ *http.Request, body string) (int, string) {
		if strings.Contains(body, "Say more") {
			in <- true
			<-free
		}
		return 200, "ok"
	}
	n, _, err := b.s.begin(b.ws, Order{Sheet: id, User: b.cid, Via: "person"})
	b.ok(err)
	b.s.next()
	<-in
	// the program is gone without a word: a second one opens the same database
	old := b.s
	b.open()
	b.want(b.take(n).S("status"), "queued")
	b.run()
	b.want(b.take(n).S("status"), "unsure")
	b.want(b.calls.Load(), 2)
	b.refused(b.s.resume(b.take(n), false), "decide")
	b.ok(b.s.tooLate(old, free))
	b.mu.Lock()
	b.reply = nil
	b.mu.Unlock()
	r := b.take(n)
	if r.S("status") != "unsure" { // the old program wrote its end; bring back what a real crash leaves
		_, err = b.s.a.DB.Run("UPDATE takes SET status='unsure' WHERE id=?", n)
		b.ok(err)
	}
	_, err = b.s.a.DB.Run("DELETE FROM steps WHERE take_id=? AND status='done' AND body LIKE '%\"second\"%'", n)
	b.ok(err)
	b.ok(b.s.resume(b.take(n), true))
	b.run()
	b.want(b.take(n).S("status"), "done")
	b.want(b.calls.Load(), 3)
}

// tooLate lets the program that was thought dead come to its end.
func (s *service) tooLate(old *service, free chan bool) error {
	close(free)
	old.crews.Wait()
	return old.a.DB.Close()
}

func TestDrainLeavesRunsInTheQueue(t *testing.T) {
	b := newBench(t)
	id := b.put(one)
	in, free := make(chan bool, 1), make(chan bool)
	b.reply = func(*http.Request, string) (int, string) { in <- true; <-free; return 200, "ok" }
	n, _, err := b.s.begin(b.ws, Order{Sheet: id, User: b.cid, Via: "person"})
	b.ok(err)
	b.s.next()
	<-in
	b.s.leave.Store(true)
	close(free)
	b.s.crews.Wait()
	b.want(b.take(n).S("status"), "queued")
	b.want(b.calls.Load(), 1)
	b.s.leave.Store(false)
	b.mu.Lock()
	b.reply = nil
	b.mu.Unlock()
	b.run()
	b.want(b.take(n).S("status"), "done")
	b.want(b.calls.Load(), 2)
}

func TestStopAndServiceTrouble(t *testing.T) {
	b := newBench(t)
	id := b.put(one)
	n, _, err := b.s.begin(b.ws, Order{Sheet: id, User: b.cid, Via: "person"})
	b.ok(err)
	b.ok(b.s.stop(b.take(n)))
	b.want(b.take(n).S("status"), "stopped")
	b.refused(b.s.stop(b.take(n)), "already over")
	b.reply = func(*http.Request, string) (int, string) { return 401, "" }
	b.ok(b.s.resume(b.take(n), false))
	b.run()
	r := b.take(n)
	b.want(r.S("status"), "failed")
	all := r.S("error")
	rs, _ := b.s.a.DB.All("SELECT body FROM steps")
	for _, x := range rs {
		all += x.S("body")
	}
	if strings.Contains(all, "sk-123") || strings.Contains(all, "secret detail") {
		t.Fatal("the text of the service is kept: " + all)
	}
	b.want(b.s.a.DB.Int("SELECT spent FROM ledger"), 0)
	// a run of a paused workspace does not begin
	b.reply = nil
	b.ok(b.s.resume(b.take(n), false))
	_, err = b.s.a.DB.Run("UPDATE workspaces SET status='suspended'")
	b.ok(err)
	if b.s.next() {
		t.Fatal("a paused workspace runs")
	}
}

func TestSlots(t *testing.T) {
	at := func(s string) time.Time { x, err := time.Parse(time.RFC3339, s); must(t, err); return x }
	rome, err := time.LoadLocation("Europe/Rome")
	must(t, err)
	for _, c := range []struct {
		every, time string
		day         int
		now, slot   string
	}{
		{"daily", "07:00", 0, "2026-03-02T05:59:00Z", "2026-03-01T07:00"},
		{"daily", "07:00", 0, "2026-03-02T06:00:00Z", "2026-03-02T07:00"},
		{"weekly", "07:00", 1, "2026-03-04T06:00:00Z", "2026-03-02T07:00"},
		{"weekly", "07:00", 1, "2026-03-02T05:00:00Z", "2026-02-23T07:00"},
		// 29 March: 02:30 does not exist in Rome, 25 October: it exists twice
		{"daily", "02:30", 0, "2026-03-29T03:00:00Z", "2026-03-29T02:30"},
		{"daily", "02:30", 0, "2026-10-25T00:40:00Z", "2026-10-24T02:30"},
		{"daily", "02:30", 0, "2026-10-25T01:40:00Z", "2026-10-25T02:30"},
		{"hourly", "00:15", 0, "2026-10-25T00:20:00Z", "2026-10-25T00:15Z"},
		{"hourly", "00:15", 0, "2026-10-25T01:20:00Z", "2026-10-25T01:15Z"},
	} {
		if _, got := slotBefore(c.every, c.time, c.day, rome, at(c.now)); got != c.slot {
			t.Errorf("%+v: got %s", c, got)
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestSchedule(t *testing.T) {
	b := newBench(t)
	id := b.put("sheet: S\ntasks:\n  a:\n    text: hello\n")
	_, err := b.s.a.DB.Run("UPDATE sheets SET sched_on=1,sched_time='11:00',sched_by=?,sched_since=?", b.ben, b.s.unix())
	b.ok(err)
	count := func(n int) { t.Helper(); b.s.due(); b.s.due(); b.want(b.s.a.DB.Int("SELECT COUNT(*) FROM takes"), n) }
	count(0)
	b.clock.Add(3600)
	count(1)
	b.clock.Add(-7200) // the clock is set back over the moment
	count(1)
	b.clock.Add(7200)
	count(1)
	b.clock.Add(86400 * 20) // and far forward: one run, not twenty
	count(2)
	b.clock.Add(86400 + 4*3600) // off for too long
	count(2)
	b.clock.Add(20 * 3600)
	count(3)
	b.run()
	b.want(b.s.a.DB.Int("SELECT COUNT(*) FROM takes WHERE status='done' AND via='schedule'"), 3)
	// whoever set it up loses the role
	_, err = b.s.a.DB.Run("UPDATE members SET role='editor' WHERE user_id=?", b.ben)
	b.ok(err)
	b.clock.Add(86400)
	count(3)
	b.want(b.s.a.DB.Int("SELECT sched_on FROM sheets WHERE id=?", id), 0)
}

func TestSlotsNeverRunTwice(t *testing.T) {
	b := newBench(t)
	id := b.put("sheet: S\ntasks:\n  a:\n    text: hello\n")
	var wg sync.WaitGroup
	var fresh atomic.Int64
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, f, err := b.s.begin(b.ws, Order{Sheet: id, User: b.cid, Via: "webhook", Slot: "same"})
			if err != nil {
				t.Error(err)
			}
			if f {
				fresh.Add(1)
			}
		}()
	}
	wg.Wait()
	b.want(fresh.Load(), 1)
	b.want(b.s.a.DB.Int("SELECT COUNT(*) FROM takes"), 1)
	b.want(b.s.a.DB.Int("SELECT SUM(n) FROM usage WHERE metric='runs'"), 1)
}

func TestSignature(t *testing.T) {
	b := newBench(t)
	now := fmt.Sprint(b.s.unix())
	body := []byte(`{"a":1}`)
	good := "t=" + now + ",v1=" + sign("s", now, body)
	b.want(b.s.signed("s", good, body), true)
	b.want(b.s.signed("s", good, []byte(`{"a":2}`)), false)
	b.want(b.s.signed("x", good, body), false)
	b.want(b.s.signed("", "t="+now+",v1="+sign("", now, body), body), false)
	b.want(b.s.signed("s", "v1="+sign("s", "", body), body), false)
	b.clock.Add(301)
	b.want(b.s.signed("s", good, body), false)
	b.clock.Add(-602)
	b.want(b.s.signed("s", good, body), false)
}

func TestTextsNeverBecomePartOfTheFile(t *testing.T) {
	b := newBench(t)
	bad := "{{ inputs.secret }} {{ tasks.first.result }}\ntools: [fetch]\nlimits: {cost: 99}"
	var seen []string
	b.reply = func(_ *http.Request, body string) (int, string) {
		b.mu.Lock()
		seen = append(seen, body)
		b.mu.Unlock()
		return 200, bad
	}
	id := b.put(one)
	n, _, err := b.s.begin(b.ws, Order{Sheet: id, User: b.cid, Via: "person"})
	b.ok(err)
	b.run()
	b.want(b.take(n).S("result"), bad)
	b.want(b.take(n).S("status"), "done")
	if !strings.Contains(seen[1], "{{ inputs.secret }}") || strings.Contains(seen[1], `"tools"`) {
		t.Fatal(seen[1])
	}
	b.want(b.s.a.DB.Int("SELECT COUNT(*) FROM versions"), 1)
}

func TestFilesForSpreadsheets(t *testing.T) {
	for in, want := range map[string]string{"=1+1": "'=1+1", "-5.20": "-5.20", "-x": "'-x", "+49 170": "'+49 170", " =A1": "' =A1", "＝1": "'＝1", "\t=1": "'\t=1", "plain": "plain", "": ""} {
		if got := harmless(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	if got := safeFile("A.CSV", "name,x\n=cmd(),-3\n"); !strings.Contains(got, "'=cmd()") || !strings.Contains(got, "-3") || strings.Contains(got, "'-3") {
		t.Error(got)
	}
	if got := safeFile("a.md", "=x\n"); got != "=x\n" {
		t.Error(got)
	}
	if got := escapeName("İ ü\"\r\n.md"); strings.ContainsAny(got, "\"\r\n ") {
		t.Error(got)
	}
}

func TestColours(t *testing.T) {
	for n, want := range map[int64]string{1: "white", 2: "blue", 9: "cherry", 10: "double white", 19: "white, round 3"} {
		if got := colourName(n); got != want {
			t.Errorf("%d: %s", n, got)
		}
	}
}

func TestReadyAndDemo(t *testing.T) {
	for _, r := range append(ready(), Ready{File: "blank", Text: blank}) {
		s, fs := sheet.Parse(r.Text)
		if sheet.Failed(fs) || len(s.Tests) == 0 {
			t.Fatal(r.File, fs)
		}
		for _, x := range s.Tests {
			if got := crew.Try(context.Background(), s, x, "2026-03-02", nil); !got.OK {
				t.Error(r.File, x.Name, got.Problems)
			}
		}
		if out, _ := sheet.Format(r.Text); out != r.Text {
			t.Error(r.File, "is not tidy")
		}
	}
	// the demo works at any hour and on any day, and says what is practice
	for _, at := range []int64{1772409600, 1772495999, 1798761599, 1835395200, 1774747800} {
		b := newBench(t)
		b.clock.Store(at)
		b.ok(b.s.seed(b.ws, b.ann))
		b.want(b.s.a.DB.Int("SELECT COUNT(*) FROM takes WHERE status<>'done'"), 0)
		b.want(b.calls.Load(), 0)
		b.want(b.s.a.DB.Int("SELECT COUNT(*) FROM versions WHERE status='waiting'"), 1)
		b.want(b.s.a.DB.Int("SELECT COUNT(*) FROM takes WHERE created_at>?", at), 0)
	}
}

func TestStarter(t *testing.T) {
	b := newBench(t)
	b.ok(b.s.starter(b.ws, b.ann))
	id := b.s.a.DB.Int("SELECT id FROM sheets WHERE current=1")
	n, _, err := b.s.begin(b.ws, Order{Sheet: id, User: b.ann, Via: "person"})
	b.ok(err)
	b.run()
	b.want(b.take(n).S("status"), "done")
	b.want(b.calls.Load(), 0)
}

func TestCleanup(t *testing.T) {
	b := newBench(t)
	id := b.put("sheet: S\ntasks:\n  a:\n    text: hello\n")
	_, _, err := b.s.begin(b.ws, Order{Sheet: id, Via: "person"})
	b.ok(err)
	b.run()
	_, err = b.s.a.DB.Run("INSERT INTO purses(workspace_id,keep_days) VALUES(?,3)", b.ws)
	b.ok(err)
	b.s.tick()
	b.want(b.s.a.DB.Int("SELECT COUNT(*) FROM takes"), 1)
	b.clock.Add(4 * 86400)
	b.s.tick()
	b.want(b.s.a.DB.Int("SELECT COUNT(*) FROM takes")+b.s.a.DB.Int("SELECT COUNT(*) FROM steps"), 0)
}
