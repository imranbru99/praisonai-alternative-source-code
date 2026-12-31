package crew

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/imranbru99/praisonai-alternative-source-code/internal/agent"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/sheet"
)

const maxResult = 400 << 10

// job is one use of a tool with everything it is given.
type job struct {
	tool, paper, table, column, how, by, url string
	from, lines, round                       int64
	view                                     sheet.View
	expr                                     *sheet.Expr
	vals                                     sheet.Values
}

// use runs a tool. papers and hosts are what the file allows, nothing else can be opened.
func (r *Run) use(ctx context.Context, j job, papers, hosts []string) (string, bool, error) {
	open := func() (string, error) {
		if !slices.Contains(papers, j.paper) {
			return "", fmt.Errorf("the paper “%s” is not among those this agent may open", sheet.Short(j.paper, 60))
		}
		return r.Env.Paper(j.paper)
	}
	switch j.tool {
	case "read_text":
		s, err := open()
		if err != nil {
			return "", false, err
		}
		s = strings.TrimSuffix(strings.ReplaceAll(strings.TrimPrefix(s, "\ufeff"), "\r\n", "\n"), "\n")
		if j.from > 1 || j.lines > 0 {
			ls := strings.Split(s, "\n")
			from := min(int64(len(ls)), max(j.from, 1)-1)
			to := int64(len(ls))
			if j.lines > 0 {
				to = min(to, from+j.lines)
			}
			s = strings.Join(ls[from:to], "\n")
		}
		return s, false, nil
	case "read_table", "filter_table":
		s := j.table
		if j.tool == "read_table" {
			var err error
			if s, err = open(); err != nil {
				return "", false, err
			}
		}
		t, err := sheet.ReadTable(s)
		if err != nil {
			return "", false, err
		}
		if t, err = t.See(j.view, j.vals); err != nil {
			return "", false, err
		}
		return t.String(), true, nil
	case "total":
		t, err := sheet.ReadTable(j.table)
		if err != nil {
			return "", false, err
		}
		if !slices.Contains(sheet.Hows, j.how) {
			return "", false, fmt.Errorf("“how” has to be one of: %s", strings.Join(sheet.Hows, ", "))
		}
		s, err := t.Total(j.column, j.how, j.by)
		return s, j.by != "", err
	case "calculate":
		places := -1
		if j.round >= 0 {
			places = int(j.round)
		}
		s, err := j.expr.Sum(j.vals, places)
		return s, false, err
	case "fetch":
		s, err := r.Env.Fetch(ctx, j.url, hosts)
		return s, false, err
	}
	return "", false, errors.New("this tool is not known")
}

// given prepares a tool for a task that uses it directly.
func given(t *sheet.Task, v sheet.Values) (job, error) {
	j := job{tool: t.Use, vals: v, round: -1}
	for k, g := range t.With {
		s, err := g.Text.Fill(v)
		if err != nil {
			return j, err
		}
		switch k {
		case "paper":
			j.paper = s
		case "table":
			j.table = s
		case "column":
			j.column = s
		case "how":
			j.how = s
		case "by":
			j.by = s
		case "url":
			// values become a part of the address, never a new host
			var b strings.Builder
			for _, p := range g.Text {
				if p.Ref == nil {
					b.WriteString(p.Text)
					continue
				}
				x, _ := v(*p.Ref)
				b.WriteString(url.QueryEscape(strings.TrimSpace(x)))
			}
			j.url = b.String()
		case "from_line":
			j.from = g.Num
		case "lines":
			j.lines = g.Num
		case "round":
			j.round = g.Num
		case "limit":
			j.view.Limit = int(g.Num)
		case "sort":
			j.view.Sort = s
		case "columns":
			j.view.Columns = g.List
		case "where":
			j.view.Where = g.Expr
		case "expression":
			j.expr = g.Expr
		}
	}
	return j, nil
}

// asked reads what a model wants to give to a tool.
func asked(name, args string) (job, error) {
	j := job{tool: name, round: -1, vals: func(sheet.Ref) (string, bool) { return "", false }}
	t := sheet.ToolNamed(name)
	if t == nil {
		return j, errors.New("this tool is not known")
	}
	if len(args) > 200000 {
		return j, errors.New("this is too long")
	}
	in := map[string]any{}
	d := json.NewDecoder(strings.NewReader(args))
	d.UseNumber()
	if strings.TrimSpace(args) != "" && d.Decode(&in) != nil {
		return j, errors.New("the values are not a JSON object")
	}
	for _, k := range t.Args {
		v, has := in[k.Name]
		if !has || v == nil || v == "" {
			if k.Must {
				return j, fmt.Errorf("“%s” is missing", k.Name)
			}
			continue
		}
		s := fmt.Sprint(v)
		n := int64(0)
		if kind, _, _ := strings.Cut(k.Type, ":"); kind == "number" {
			if _, err := fmt.Sscan(s, &n); err != nil || n < 0 || n > 1000000 || k.Name == "round" && n > 20 {
				return j, fmt.Errorf("“%s” has to be a whole number", k.Name)
			}
		}
		var err error
		switch k.Name {
		case "paper":
			j.paper = s
		case "table":
			j.table = s
		case "column":
			j.column = s
		case "how":
			j.how = s
		case "by":
			j.by = s
		case "url":
			j.url = s
		case "from_line":
			j.from = n
		case "lines":
			j.lines = n
		case "round":
			j.round = n
		case "limit":
			j.view.Limit = int(n)
		case "sort":
			j.view.Sort = s
		case "columns":
			l, ok := v.([]any)
			if !ok {
				return j, errors.New("“columns” has to be a list")
			}
			for _, x := range l {
				j.view.Columns = append(j.view.Columns, fmt.Sprint(x))
			}
		case "where":
			j.view.Where, err = sheet.ParseCondition(s)
		case "expression":
			j.expr, err = sheet.ParseSum(s)
		}
		if err != nil {
			return j, err
		}
	}
	return j, nil
}

// Fetcher opens public pages at the given hosts. Redirects to another host are not followed.
func Fetcher(private bool) func(context.Context, string, []string) (string, error) {
	return func(ctx context.Context, address string, hosts []string) (string, error) {
		ok := func(u *url.URL) error {
			if u.Scheme != "https" && !(private && u.Scheme == "http") {
				return errors.New("only https addresses are opened")
			}
			if u.User != nil {
				return errors.New("addresses with a name and a password are not opened")
			}
			if !slices.Contains(hosts, strings.ToLower(u.Hostname())) {
				return fmt.Errorf("the host %s is not among those this sheet may open", sheet.Short(u.Hostname(), 80))
			}
			if p := u.Port(); p != "" && p != "443" && !private {
				return errors.New("only the usual port is opened")
			}
			return nil
		}
		u, err := url.Parse(address)
		if err != nil {
			return "", errors.New("the address cannot be read")
		}
		if err := ok(u); err != nil {
			return "", err
		}
		c := agent.Client(private, 25*time.Second)
		c.CheckRedirect = func(q *http.Request, via []*http.Request) error {
			if len(via) > 4 {
				return errors.New("there are too many redirects")
			}
			if err := ok(q.URL); err != nil {
				return fmt.Errorf("the page leads elsewhere: %w", err)
			}
			return nil
		}
		q, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
		if err != nil {
			return "", errors.New("the address cannot be read")
		}
		q.Close = true
		q.Header.Set("User-Agent", "callsheet/1.0")
		q.Header.Set("Accept", "text/html, text/plain, text/csv, application/json;q=0.9")
		res, err := c.Do(q)
		if err != nil {
			var ue *url.Error
			if errors.As(err, &ue) && strings.HasPrefix(ue.Err.Error(), "the page leads") {
				return "", ue.Err
			}
			if strings.Contains(err.Error(), "private and local") {
				return "", errors.New("private and local addresses are blocked")
			}
			return "", errors.New("the page could not be reached")
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return "", fmt.Errorf("the page answered with status %d", res.StatusCode)
		}
		b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20+1))
		if err != nil {
			return "", errors.New("the page broke off")
		}
		if len(b) > 1<<20 {
			return "", errors.New("the page is larger than 1 MB")
		}
		if !utf8.Valid(b) || slices.Contains(b, 0) {
			return "", errors.New("the page is not UTF-8 text")
		}
		s, kind := string(b), res.Header.Get("Content-Type")
		if strings.Contains(kind, "html") || kind == "" && strings.HasPrefix(strings.TrimSpace(s), "<") {
			s = agent.Text(s)
		}
		return strings.TrimSpace(s), nil
	}
}
