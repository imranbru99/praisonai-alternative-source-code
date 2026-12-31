// Package app contains the product modules.
package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/imranbru99/praisonai-alternative-source-code/internal/platform"
)

type (
	// Row is a database record.
	Row = platform.Row
	ctx = platform.Ctx
)

func userErr(f string, a ...any) error { return platform.UserError(fmt.Sprintf(f, a...)) }

// sentence makes a message of the inner packages fit for people.
func sentence(err error) error {
	s := err.Error()
	r, n := utf8.DecodeRuneInString(s)
	s = string(unicode.ToUpper(r)) + s[n:]
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return platform.UserError(s)
}

const schema = `
CREATE TABLE IF NOT EXISTS sheets(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, user_id INTEGER NOT NULL, name TEXT NOT NULL, current INTEGER NOT NULL DEFAULT 0, latest INTEGER NOT NULL DEFAULT 0,
 form_on INTEGER NOT NULL DEFAULT 0, form_token TEXT NOT NULL DEFAULT '', form_intro TEXT NOT NULL DEFAULT '', form_day INTEGER NOT NULL DEFAULT 50, form_person INTEGER NOT NULL DEFAULT 5,
 hook_on INTEGER NOT NULL DEFAULT 0, hook_token TEXT NOT NULL DEFAULT '', hook_secret TEXT NOT NULL DEFAULT '', hook_by INTEGER NOT NULL DEFAULT 0,
 sched_on INTEGER NOT NULL DEFAULT 0, sched_every TEXT NOT NULL DEFAULT 'daily', sched_time TEXT NOT NULL DEFAULT '07:00', sched_day INTEGER NOT NULL DEFAULT 1, sched_zone TEXT NOT NULL DEFAULT 'UTC', sched_inputs TEXT NOT NULL DEFAULT '{}', sched_by INTEGER NOT NULL DEFAULT 0, sched_since INTEGER NOT NULL DEFAULT 0,
 created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS ux_sheets_name ON sheets(workspace_id,name);
CREATE UNIQUE INDEX IF NOT EXISTS ux_sheets_form ON sheets(form_token) WHERE form_token<>'';
CREATE UNIQUE INDEX IF NOT EXISTS ux_sheets_hook ON sheets(hook_token) WHERE hook_token<>'';
CREATE TABLE IF NOT EXISTS versions(id INTEGER PRIMARY KEY AUTOINCREMENT, sheet_id INTEGER NOT NULL REFERENCES sheets(id) ON DELETE CASCADE, n INTEGER NOT NULL, text TEXT NOT NULL, note TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, wider INTEGER NOT NULL DEFAULT 0, against INTEGER NOT NULL DEFAULT 0, user_id INTEGER NOT NULL, decided_by INTEGER NOT NULL DEFAULT 0, decided_at INTEGER NOT NULL DEFAULT 0, say TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, UNIQUE(sheet_id,n));
CREATE TABLE IF NOT EXISTS takes(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, sheet_id INTEGER NOT NULL REFERENCES sheets(id) ON DELETE CASCADE, version INTEGER NOT NULL, user_id INTEGER NOT NULL DEFAULT 0, via TEXT NOT NULL, slot TEXT, practice TEXT NOT NULL DEFAULT '', token TEXT NOT NULL DEFAULT '', inputs TEXT NOT NULL, day TEXT NOT NULL,
 status TEXT NOT NULL DEFAULT 'queued', stop INTEGER NOT NULL DEFAULT 0, result TEXT NOT NULL DEFAULT '', is_table INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '', task TEXT NOT NULL DEFAULT '', line INTEGER NOT NULL DEFAULT 0, cost INTEGER NOT NULL DEFAULT 0, asked INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, started_at INTEGER NOT NULL DEFAULT 0, ended_at INTEGER NOT NULL DEFAULT 0);
CREATE UNIQUE INDEX IF NOT EXISTS ux_takes_slot ON takes(sheet_id,via,slot) WHERE slot IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS ux_takes_token ON takes(token) WHERE token<>'';
CREATE INDEX IF NOT EXISTS ix_takes_ws ON takes(workspace_id,id);
CREATE INDEX IF NOT EXISTS ix_takes_status ON takes(status);
CREATE TABLE IF NOT EXISTS steps(id INTEGER PRIMARY KEY AUTOINCREMENT, take_id INTEGER NOT NULL REFERENCES takes(id) ON DELETE CASCADE, kind TEXT NOT NULL, status TEXT NOT NULL, cost INTEGER NOT NULL DEFAULT 0, body TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS ix_steps ON steps(take_id,id);
CREATE TABLE IF NOT EXISTS takefiles(id INTEGER PRIMARY KEY AUTOINCREMENT, take_id INTEGER NOT NULL REFERENCES takes(id) ON DELETE CASCADE, name TEXT NOT NULL, text TEXT NOT NULL, UNIQUE(take_id,name));
CREATE TABLE IF NOT EXISTS takepapers(id INTEGER PRIMARY KEY AUTOINCREMENT, take_id INTEGER NOT NULL REFERENCES takes(id) ON DELETE CASCADE, name TEXT NOT NULL, text TEXT NOT NULL, UNIQUE(take_id,name));
CREATE TABLE IF NOT EXISTS purses(workspace_id INTEGER PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE, month_max INTEGER NOT NULL DEFAULT 10000000, price_in TEXT NOT NULL DEFAULT '', price_out TEXT NOT NULL DEFAULT '', keep_days INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS ledger(workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, month TEXT NOT NULL, spent INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(workspace_id,month));
CREATE TABLE IF NOT EXISTS answers(workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, hash TEXT NOT NULL, reply TEXT NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY(workspace_id,hash));
`

// The states of a version.
const (
	vWaiting  = "waiting"  // somebody else has to look at it
	vCurrent  = "in force" // new runs use it
	vEarlier  = "earlier"
	vRefused  = "refused"
	vReplaced = "replaced" // a newer version came before the decision
)

type service struct {
	a     *platform.App
	bg    context.Context
	wake  chan struct{}
	now   func() time.Time
	leave atomic.Bool    // the program is about to end
	crews sync.WaitGroup // runs that are under way
	mu    sync.Mutex
	busy  map[int64]int // runs under way for each workspace
	hold  atomic.Bool   // the demo and tests start runs by hand
}

func newService(bg context.Context, a *platform.App) *service {
	return &service{a: a, bg: bg, wake: make(chan struct{}, 1), now: time.Now, busy: map[int64]int{}}
}

var running atomic.Pointer[service]

// Setup adds the product to the platform.
func Setup(bg context.Context, a *platform.App) error {
	s := newService(bg, a)
	if err := s.prepare(); err != nil {
		return err
	}
	running.Store(s)
	go s.loop()
	a.Every(bg, 15*time.Second, func(context.Context) { s.tick() })
	return nil
}

// Drain waits until no request to a model is out, so that fewer runs have to ask a person after a restart.
func Drain(d time.Duration) {
	s := running.Load()
	if s == nil {
		return
	}
	s.leave.Store(true)
	done := make(chan struct{})
	go func() { s.crews.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
	}
}

func (s *service) prepare() error {
	if _, err := s.a.DB.Exec(schema); err != nil {
		return err
	}
	if err := s.modules(); err != nil {
		return err
	}
	s.sheetRoutes()
	s.takeRoutes()
	s.startRoutes()
	s.moneyRoutes()
	s.apiRoutes()
	s.a.Dashboard = s.overview
	s.a.Starter = s.starter
	// what was under way when the program ended goes on. A request that was out then waits for a person
	_, err := s.a.DB.Run("UPDATE takes SET status='queued' WHERE status='running'")
	return err
}

func (s *service) nudge() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *service) unix() int64 { return s.now().Unix() }

// tx is a transaction with the helpers of the database.
type tx struct{ *sql.Tx }

func (t tx) one(q string, args ...any) (Row, error) {
	rows, err := t.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil || !rows.Next() {
		return nil, errors.Join(err, rows.Err())
	}
	vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, err
	}
	r := Row{}
	for i, c := range cols {
		if b, ok := vals[i].([]byte); ok {
			r[c] = string(b)
		} else {
			r[c] = vals[i]
		}
	}
	return r, nil
}

func (t tx) num(q string, args ...any) int64 {
	var n sql.NullInt64
	if t.QueryRow(q, args...).Scan(&n) != nil {
		return 0
	}
	return n.Int64
}

func (t tx) run(q string, args ...any) error { _, err := t.Exec(q, args...); return err }

func (t tx) insert(table string, r Row) (int64, error) {
	cols, marks, args := []string{}, []string{}, []any{}
	for k, v := range r {
		cols, marks, args = append(cols, k), append(marks, "?"), append(args, v)
	}
	res, err := t.Exec("INSERT INTO "+table+"("+strings.Join(cols, ",")+") VALUES("+strings.Join(marks, ",")+")", args...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// all does everything in fn or nothing.
func (s *service) all(fn func(tx) error) error {
	t, err := s.a.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = t.Rollback() }()
	if err := fn(tx{t}); err != nil {
		return err
	}
	return t.Commit()
}

// clean cuts a text to n characters and removes signs that are not text.
func clean(s string, n int) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\r\n", "\n"), "")
	s = strings.Map(func(r rune) rune {
		if r < ' ' && r != '\n' && r != '\t' || r == 0x7f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return -1
		}
		return r
	}, s)
	r := []rune(strings.TrimSpace(s))
	return string(r[:min(n, len(r))])
}

func pack(v any) string { b, _ := json.Marshal(v); return string(b) }

func texts(s string) map[string]string {
	m := map[string]string{}
	_ = json.Unmarshal([]byte(s), &m)
	return m
}

// people maps the members of a workspace to their names. Whoever left is a former member.
func (s *service) people(ws int64) func(any) string {
	rs, _ := s.a.DB.All("SELECT u.id,u.name FROM users u JOIN members m ON m.user_id=u.id WHERE m.workspace_id=?", ws)
	m := map[int64]string{}
	for _, r := range rs {
		m[r.I("id")] = r.S("name")
	}
	return func(id any) string {
		n := Row{"n": id}.I("n")
		if n == 0 {
			return "nobody"
		}
		if v := m[n]; v != "" {
			return v
		}
		return "a former member"
	}
}

func (s *service) live(ws, take int64) {
	s.a.Hub.Publish(fmt.Sprintf("ws:%d", ws), "take", Row{"id": take})
}

// tick starts what is due, turns off starts of people who left, and deletes what is old.
func (s *service) tick() {
	s.due()
	rs, err := s.a.DB.All("SELECT workspace_id,keep_days FROM purses WHERE keep_days>0")
	if err != nil {
		return
	}
	for _, r := range rs {
		_, _ = s.a.DB.Run("DELETE FROM takes WHERE workspace_id=? AND ended_at>0 AND ended_at<?", r.I("workspace_id"), s.unix()-r.I("keep_days")*86400)
	}
	_, _ = s.a.DB.Run("DELETE FROM answers WHERE created_at<?", s.unix()-90*86400)
	s.nudge()
}

var errGone = platform.ErrNotFound
