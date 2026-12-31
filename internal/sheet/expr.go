package sheet

import (
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Ref points to a value that is known only during a run, such as tasks.late.result.
type Ref struct {
	Scope, Name, Field string
	Line, Col          int
}

func (r Ref) String() string {
	s := r.Scope
	if r.Name != "" {
		s += "." + r.Name
	}
	if r.Field != "" {
		s += "." + r.Field
	}
	return s
}

// Values answers references. ok is false when there is nothing under this name.
type Values func(Ref) (string, bool)

// Expr is a condition or a sum. It has no functions and cannot change anything.
type Expr struct {
	op    string // num, text, ref, col, and, or, not, neg, + - * / == != > < >= <= contains
	val   string
	ref   Ref
	kids  []*Expr
	Src   string
	Line  int
	Col   int
	calcs bool
}

type token struct {
	kind, val string
	at        int
}

type exprError struct{ msg string }

func bad(f string, a ...any) { panic(exprError{fmt.Sprintf(f, a...)}) }

func catch(err *error) {
	if v := recover(); v != nil {
		e, ok := v.(exprError)
		if !ok {
			panic(v)
		}
		*err = errors.New(e.msg)
	}
}

func nameRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) || r == '_'
}

func tokens(s string) []token {
	out := []token{}
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == ' ' || r == '\n' || r == '\t':
			i += n
			continue
		case r >= '0' && r <= '9' || r == '.' && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9':
			j := i
			for j < len(s) && (s[j] >= '0' && s[j] <= '9' || s[j] == '.') {
				j++
			}
			if _, ok := Number(s[i:j]); !ok {
				bad("“%s” is not a number. Write 1200 or 12.5.", s[i:j])
			}
			if x, _ := utf8.DecodeRuneInString(s[j:]); j < len(s) && nameRune(x) {
				bad("“%s” begins like a number and goes on like a name.", s[i:j+1])
			}
			out = append(out, token{"num", s[i:j], i})
			i = j
		case r == '"' || r == '\'':
			j := strings.IndexRune(s[i+1:], r)
			if j < 0 {
				bad("The closing quote is missing.")
			}
			out = append(out, token{"text", s[i+1 : i+1+j], i})
			i += j + 2
		case r == '[':
			j := strings.IndexByte(s[i:], ']')
			if j < 0 {
				bad("The closing bracket ] is missing.")
			}
			out = append(out, token{"col", strings.TrimSpace(s[i+1 : i+j]), i})
			i += j + 1
		case nameRune(r):
			j := i
			for j < len(s) {
				x, k := utf8.DecodeRuneInString(s[j:])
				if nameRune(x) {
					j += k
					continue
				}
				if (x == '-' || x == '.') && j+1 < len(s) {
					if y, _ := utf8.DecodeRuneInString(s[j+1:]); nameRune(y) {
						j++
						continue
					}
				}
				break
			}
			w := s[i:j]
			k := "name"
			if w == "and" || w == "or" || w == "not" || w == "contains" {
				k = w
			}
			out = append(out, token{k, w, i})
			i = j
		default:
			two := ""
			if i+1 < len(s) {
				two = s[i : i+2]
			}
			switch {
			case two == "==" || two == "!=" || two == ">=" || two == "<=":
				out = append(out, token{two, two, i})
				i += 2
			case strings.ContainsRune("+-*/()><", r):
				out = append(out, token{string(r), string(r), i})
				i++
			case r == '=':
				bad("To compare, write == with two signs.")
			case two == "&&" || two == "||":
				bad("Write and, or, not in words.")
			case two == "{{":
				bad("Braces are not needed here. Write the name alone, for example inputs.week.")
			default:
				bad("“%c” has no meaning here.", r)
			}
		}
	}
	return out
}

type exprParser struct {
	ts    []token
	i     int
	depth int
	calc  bool
}

func (p *exprParser) is(k string) bool { return p.i < len(p.ts) && p.ts[p.i].kind == k }
func (p *exprParser) take(k string) bool {
	if p.is(k) {
		p.i++
		return true
	}
	return false
}

// ParseCondition reads something like: tasks.late.count > 0 and inputs.week != "".
func ParseCondition(s string) (*Expr, error) { return parseExpr(s, false) }

// ParseSum reads something like: tasks.total.result / 60 + 1.
func ParseSum(s string) (*Expr, error) { return parseExpr(s, true) }

func parseExpr(s string, calc bool) (e *Expr, err error) {
	defer catch(&err)
	if len(s) > 2000 {
		bad("This is longer than 2,000 signs.")
	}
	p := &exprParser{ts: tokens(s), calc: calc}
	if len(p.ts) == 0 {
		bad("Something to work out is missing here.")
	}
	if calc {
		e = p.sum()
	} else {
		e = p.or()
	}
	if p.i < len(p.ts) {
		bad("“%s” was not expected here.", p.ts[p.i].val)
	}
	if !calc && !e.truth() {
		bad("This is a value, not a question. Compare it with something, for example: %s != \"\".", s)
	}
	e.Src, e.calcs = s, calc
	return e, nil
}

func (e *Expr) truth() bool {
	switch e.op {
	case "and", "or", "not", "==", "!=", ">", "<", ">=", "<=", "contains":
		return true
	}
	return false
}

func (p *exprParser) deeper() {
	if p.depth++; p.depth > 40 {
		bad("There are too many brackets inside each other.")
	}
}

func (p *exprParser) or() *Expr {
	e := p.and()
	for p.take("or") {
		e = both("or", e, p.and())
	}
	return e
}

func (p *exprParser) and() *Expr {
	e := p.not()
	for p.take("and") {
		e = both("and", e, p.not())
	}
	return e
}

func both(op string, a, b *Expr) *Expr {
	if !a.truth() || !b.truth() {
		bad("On both sides of “%s” there has to be a whole comparison.", op)
	}
	return &Expr{op: op, kids: []*Expr{a, b}}
}

func (p *exprParser) not() *Expr {
	if p.take("not") {
		p.deeper()
		e := p.not()
		if !e.truth() {
			bad("After “not” there has to be a comparison.")
		}
		return &Expr{op: "not", kids: []*Expr{e}}
	}
	a := p.sum()
	for _, op := range []string{"==", "!=", ">=", "<=", ">", "<", "contains"} {
		if p.take(op) {
			b := p.sum()
			if a.truth() || b.truth() {
				bad("Two comparisons cannot be compared with each other. Join them with and.")
			}
			for _, o := range []string{"==", "!=", ">=", "<=", ">", "<", "contains"} {
				if p.is(o) {
					bad("Only two values can be compared at once. Join comparisons with and.")
				}
			}
			return &Expr{op: op, kids: []*Expr{a, b}}
		}
	}
	return a
}

func (p *exprParser) sum() *Expr {
	e := p.product()
	for p.is("+") || p.is("-") {
		op := p.ts[p.i].kind
		p.i++
		e = p.arith(op, e, p.product())
	}
	return e
}

func (p *exprParser) product() *Expr {
	e := p.sign()
	for p.is("*") || p.is("/") {
		op := p.ts[p.i].kind
		p.i++
		e = p.arith(op, e, p.sign())
	}
	return e
}

func (p *exprParser) arith(op string, a, b *Expr) *Expr {
	if a.truth() || b.truth() || a.op == "text" || b.op == "text" {
		bad("“%s” works with numbers only.", op)
	}
	return &Expr{op: op, kids: []*Expr{a, b}}
}

func (p *exprParser) sign() *Expr {
	if p.take("-") {
		p.deeper()
		return p.arith("*", &Expr{op: "num", val: "-1"}, p.sign())
	}
	if p.i >= len(p.ts) {
		bad("Something is missing at the end.")
	}
	t := p.ts[p.i]
	p.i++
	switch t.kind {
	case "num", "text":
		return &Expr{op: t.kind, val: t.val}
	case "col":
		return &Expr{op: "col", val: t.val}
	case "(":
		p.deeper()
		var e *Expr
		if p.calc {
			e = p.sum()
		} else {
			e = p.or()
		}
		if !p.take(")") {
			bad("The closing bracket ) is missing.")
		}
		return e
	case "name":
		if r, ok := parseRef(t.val); ok {
			r.Col = t.at
			return &Expr{op: "ref", ref: r}
		}
		if strings.Contains(t.val, ".") {
			bad("“%s” is not known. Values begin with inputs., tasks., item or last.", t.val)
		}
		return &Expr{op: "col", val: t.val}
	}
	bad("“%s” was not expected here.", t.val)
	return nil
}

// parseRef reads inputs.week, tasks.late.result, item, item.ship, last, result, count, run.date.
func parseRef(s string) (Ref, bool) {
	ps := strings.SplitN(s, ".", 3)
	switch {
	case ps[0] == "inputs" && len(ps) == 2:
		return Ref{Scope: "inputs", Name: ps[1]}, true
	case ps[0] == "tasks" && len(ps) == 3 && (ps[2] == "result" || ps[2] == "count"):
		return Ref{Scope: "tasks", Name: ps[1], Field: ps[2]}, true
	case ps[0] == "item" && len(ps) == 1, ps[0] == "last" && len(ps) == 1, ps[0] == "result" && len(ps) == 1, ps[0] == "count" && len(ps) == 1:
		return Ref{Scope: ps[0]}, true
	case ps[0] == "item":
		return Ref{Scope: "item", Field: strings.Join(ps[1:], ".")}, true
	case s == "run.date":
		return Ref{Scope: "run", Name: "date"}, true
	}
	return Ref{}, false
}

// Refs lists the references of an expression.
func (e *Expr) Refs() (out []Ref) {
	if e == nil {
		return nil
	}
	if e.op == "ref" {
		return []Ref{e.ref}
	}
	for _, k := range e.kids {
		out = append(out, k.Refs()...)
	}
	return out
}

// Columns lists the names that can only be columns of a table.
func (e *Expr) Columns() (out []string) {
	if e == nil {
		return nil
	}
	if e.op == "col" {
		return []string{e.val}
	}
	for _, k := range e.kids {
		out = append(out, k.Columns()...)
	}
	return out
}

var numberForm = regexp.MustCompile(`^-?\d{1,40}(\.\d{1,40})?$`)

// Number reads an exact decimal.
func Number(s string) (*big.Rat, bool) {
	s = strings.TrimSpace(s)
	if !numberForm.MatchString(s) {
		return nil, false
	}
	return new(big.Rat).SetString(s)
}

// Say writes a number. Without a finite form it is rounded to ten places.
func Say(x *big.Rat, places int) string {
	if places >= 0 {
		return x.FloatString(places)
	}
	s := x.FloatString(10)
	if y, _ := new(big.Rat).SetString(s); y.Cmp(x) != 0 {
		return s
	}
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}

func (e *Expr) value(v Values) (string, *big.Rat) {
	switch e.op {
	case "num":
		x, _ := Number(e.val)
		return e.val, x
	case "text":
		x, _ := Number(e.val)
		return e.val, x
	case "ref", "col":
		r := e.ref
		if e.op == "col" {
			r = Ref{Scope: "column", Name: e.val}
		}
		s, ok := v(r)
		if !ok {
			if e.op == "col" {
				bad("There is no column “%s”.", e.val)
			}
			bad("There is no value for %s.", r)
		}
		s = strings.TrimSpace(s)
		x, _ := Number(s)
		return s, x
	}
	a := e.kids[0].number(v)
	b := e.kids[1].number(v)
	z := new(big.Rat)
	switch e.op {
	case "+":
		z.Add(a, b)
	case "-":
		z.Sub(a, b)
	case "*":
		z.Mul(a, b)
	case "/":
		if b.Sign() == 0 {
			bad("This divides by zero.")
		}
		z.Quo(a, b)
	}
	if z.Num().BitLen()+z.Denom().BitLen() > 4000 {
		bad("The number becomes too long.")
	}
	return Say(z, -1), z
}

func (e *Expr) number(v Values) *big.Rat {
	s, x := e.value(v)
	if x == nil {
		if s == "" {
			bad("A number was expected, but %s is empty.", e.what())
		}
		bad("A number was expected, but %s is “%s”.", e.what(), Short(s, 40))
	}
	return x
}

func (e *Expr) what() string {
	switch e.op {
	case "ref":
		return e.ref.String()
	case "col":
		return "the column " + e.val
	}
	return "the value"
}

// True works out a condition.
func (e *Expr) True(v Values) (ok bool, err error) {
	defer catch(&err)
	return e.true(v), nil
}

func (e *Expr) true(v Values) bool {
	switch e.op {
	case "and":
		return e.kids[0].true(v) && e.kids[1].true(v)
	case "or":
		return e.kids[0].true(v) || e.kids[1].true(v)
	case "not":
		return !e.kids[0].true(v)
	}
	a, x := e.kids[0].value(v)
	b, y := e.kids[1].value(v)
	c := strings.Compare(a, b)
	if x != nil && y != nil {
		c = x.Cmp(y)
	} else if (x == nil) != (y == nil) && e.op != "==" && e.op != "!=" && e.op != "contains" {
		return false // a number and a word have no order
	}
	switch e.op {
	case "==":
		return c == 0
	case "!=":
		return c != 0
	case ">":
		return c > 0
	case "<":
		return c < 0
	case ">=":
		return c >= 0
	case "<=":
		return c <= 0
	}
	return strings.Contains(strings.ToLower(a), strings.ToLower(b))
}

// Sum works out a calculation.
func (e *Expr) Sum(v Values, places int) (s string, err error) {
	defer catch(&err)
	return Say(e.number(v), places), nil
}

// Short cuts a text for a message.
func Short(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}
