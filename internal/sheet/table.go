package sheet

import (
	"encoding/csv"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sort"
	"strings"
)

// Limits of a table.
const (
	maxRows  = 50000
	maxCells = 1000000
)

// Table is a list of rows with named columns. As a text it is CSV.
type Table struct {
	Cols []string
	Rows [][]string
}

// ReadTable reads CSV with commas, semicolons or tabs.
func ReadTable(s string) (*Table, error) {
	s = strings.TrimPrefix(s, "\ufeff")
	head, _, _ := strings.Cut(s, "\n")
	if strings.TrimSpace(head) == "" {
		return nil, errors.New("the table is empty: its first line has to name the columns")
	}
	r := csv.NewReader(strings.NewReader(s))
	r.FieldsPerRecord = -1
	r.Comma = ','
	for _, c := range ";\t" {
		if strings.Count(head, string(c)) > strings.Count(head, string(r.Comma)) {
			r.Comma = c
		}
	}
	t, cells := &Table{}, 0
	for {
		rec, err := r.Read()
		if rec == nil && err != nil {
			if err.Error() == "EOF" {
				return t, nil
			}
			var pe *csv.ParseError
			if errors.As(err, &pe) {
				return nil, fmt.Errorf("line %d of the table cannot be read: %v", pe.Line, pe.Err)
			}
			return nil, errors.New("the table cannot be read")
		}
		if t.Cols == nil {
			for i, c := range rec {
				c = strings.TrimSpace(c)
				if c == "" {
					return nil, fmt.Errorf("column %d of the table has no name", i+1)
				}
				if slices.Contains(t.Cols, c) {
					return nil, fmt.Errorf("the table has two columns named “%s”", c)
				}
				t.Cols = append(t.Cols, c)
			}
			continue
		}
		if len(rec) != len(t.Cols) {
			line, _ := r.FieldPos(0)
			return nil, fmt.Errorf("line %d of the table has %d cells, its head has %d", line, len(rec), len(t.Cols))
		}
		if cells += len(rec); len(t.Rows) >= maxRows || cells > maxCells {
			return nil, fmt.Errorf("the table has more than %d rows or %d cells", maxRows, maxCells)
		}
		t.Rows = append(t.Rows, rec)
	}
}

func (t *Table) String() string {
	var b strings.Builder
	w := csv.NewWriter(&b)
	_ = w.Write(t.Cols)
	_ = w.WriteAll(t.Rows)
	return strings.TrimRight(b.String(), "\n")
}

func (t *Table) col(name string) (int, error) {
	name = strings.TrimSpace(name)
	if i := slices.Index(t.Cols, name); i >= 0 {
		return i, nil
	}
	return 0, fmt.Errorf("the table has no column “%s”. %s", name, choose(name, t.Cols))
}

// View selects, sorts and shortens a table.
type View struct {
	Columns []string
	Where   *Expr
	Sort    string // a column, "column desc" for the largest first
	Limit   int
}

// See applies a view.
func (t *Table) See(v View, vals Values) (*Table, error) {
	out := &Table{Cols: t.Cols, Rows: [][]string{}}
	if v.Where != nil {
		for _, c := range v.Where.Columns() {
			if _, err := t.col(c); err != nil {
				return nil, err
			}
		}
	}
	for i, r := range t.Rows {
		if v.Where != nil {
			ok, err := v.Where.True(func(ref Ref) (string, bool) {
				if ref.Scope == "column" {
					k, err := t.col(ref.Name)
					if err != nil {
						return "", false
					}
					return r[k], true
				}
				return vals(ref)
			})
			if err != nil {
				return nil, fmt.Errorf("row %d: %w", i+1, err)
			}
			if !ok {
				continue
			}
		}
		out.Rows = append(out.Rows, r)
	}
	if v.Sort != "" {
		name, down := strings.CutSuffix(v.Sort, " desc")
		k, err := t.col(name)
		if err != nil {
			return nil, err
		}
		sort.SliceStable(out.Rows, func(i, j int) bool {
			a, b := out.Rows[i][k], out.Rows[j][k]
			if down {
				a, b = b, a
			}
			x, isX := Number(a)
			y, isY := Number(b)
			if isX && isY {
				return x.Cmp(y) < 0
			}
			if isX != isY {
				return isX
			}
			return a < b
		})
	}
	if v.Limit > 0 && len(out.Rows) > v.Limit {
		out.Rows = out.Rows[:v.Limit]
	}
	if len(v.Columns) > 0 {
		ks := []int{}
		for _, c := range v.Columns {
			k, err := t.col(c)
			if err != nil {
				return nil, err
			}
			ks = append(ks, k)
		}
		rows := make([][]string, len(out.Rows))
		for i, r := range out.Rows {
			for _, k := range ks {
				rows[i] = append(rows[i], r[k])
			}
		}
		cols := []string{}
		for _, k := range ks {
			cols = append(cols, t.Cols[k])
		}
		out = &Table{Cols: cols, Rows: rows}
	}
	return out, nil
}

// Hows are the ways to sum up a column.
var Hows = []string{"sum", "average", "smallest", "largest", "count"}

// Total sums up a column, for the whole table or for each value of another column.
func (t *Table) Total(column, how, by string) (string, error) {
	k := -1
	var err error
	if how != "count" || column != "" {
		if k, err = t.col(column); err != nil {
			return "", err
		}
	}
	g := -1
	if by != "" {
		if g, err = t.col(by); err != nil {
			return "", err
		}
	}
	type sum struct {
		n   int64
		x   *big.Rat
		has bool
	}
	order, sums := []string{}, map[string]*sum{}
	for i, r := range t.Rows {
		name := ""
		if g >= 0 {
			name = r[g]
		}
		s := sums[name]
		if s == nil {
			s = &sum{x: new(big.Rat)}
			sums[name] = s
			order = append(order, name)
		}
		s.n++
		if how == "count" {
			continue
		}
		x, ok := Number(r[k])
		if !ok {
			return "", fmt.Errorf("row %d: “%s” in the column %s is not a number. Numbers are written like 1200 or 12.5", i+1, Short(r[k], 40), t.Cols[k])
		}
		switch {
		case how == "sum" || how == "average":
			s.x.Add(s.x, x)
		case !s.has || how == "smallest" && x.Cmp(s.x) < 0 || how == "largest" && x.Cmp(s.x) > 0:
			s.x = x
		}
		s.has = true
	}
	say := func(s *sum) string {
		if how == "count" {
			return fmt.Sprint(s.n)
		}
		if how == "average" {
			return Say(new(big.Rat).Quo(s.x, new(big.Rat).SetInt64(s.n)), -1)
		}
		return Say(s.x, -1)
	}
	if g < 0 {
		s := sums[""]
		if s == nil {
			if how == "count" || how == "sum" {
				return "0", nil
			}
			return "", fmt.Errorf("the table has no rows, so there is no %s", how)
		}
		return say(s), nil
	}
	head := how
	if k >= 0 {
		head = how + " of " + t.Cols[k]
	}
	out := &Table{Cols: []string{t.Cols[g], head}}
	for _, n := range order {
		out.Rows = append(out.Rows, []string{n, say(sums[n])})
	}
	return out.String(), nil
}
