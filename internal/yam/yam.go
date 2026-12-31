// Package yam reads and writes a small, strict part of YAML. It keeps comments and
// positions, and refuses everything that two readers could understand differently.
package yam

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Limits of a file.
const (
	MaxBytes = 256 << 10
	maxDepth = 12
	maxNodes = 8000
)

// Kind of a node.
type Kind int

// The kinds.
const (
	Empty Kind = iota
	Text
	List
	Map
)

// Node is a value with its place in the file.
type Node struct {
	Kind      Kind
	Line, Col int
	Val       string
	Style     byte // 0 plain, '\'' and '"' quoted, '|' and '>' blocks
	Pairs     []*Pair
	Items     []*Item
	Flow      bool
	inside    []string // comments that stood between brackets
	Raw       bool     // a number or a yes-no value that may stand without quotes
}

// Pair is one "name: value" line.
type Pair struct {
	Key       string
	Line, Col int
	Before    []string // comments above; an empty text is an empty line
	After     string   // comment on the same line
	Value     *Node
}

// Item is one entry of a list.
type Item struct {
	Before []string
	After  string
	Value  *Node
}

// Doc is a whole file.
type Doc struct {
	Root *Node
	Tail []string
}

// Error is a mistake with its place and a way out.
type Error struct {
	Line, Col int
	Msg, Fix  string
}

func (e *Error) Error() string {
	s := fmt.Sprintf("line %d, column %d: %s", e.Line, e.Col, e.Msg)
	if e.Fix != "" {
		s += " " + e.Fix
	}
	return s
}

// Get returns the value of a key, or nil.
func (n *Node) Get(key string) *Node {
	if n == nil {
		return nil
	}
	for _, p := range n.Pairs {
		if p.Key == key {
			return p.Value
		}
	}
	return nil
}

type parser struct {
	lines  []string
	i      int
	pend   []string
	nodes  int
	starts bool
}

type failure struct{ e *Error }

// at counts columns in characters, as editors do.
func (p *parser) fail(line, at int, msg, fix string) {
	col := at + 1
	if line < len(p.lines) && at <= len(p.lines[line]) {
		col = utf8.RuneCountInString(p.lines[line][:at]) + 1
	}
	panic(failure{&Error{line + 1, col, msg, fix}})
}

// Parse reads a file. The error is always an *Error.
func Parse(src string) (d *Doc, err error) {
	if len(src) > MaxBytes {
		return nil, &Error{1, 1, fmt.Sprintf("The file has %d bytes. At most %d are read.", len(src), MaxBytes), ""}
	}
	src = strings.TrimPrefix(src, "\ufeff")
	src = strings.ReplaceAll(src, "\r\n", "\n")
	p := &parser{lines: strings.Split(src, "\n")}
	defer func() {
		if v := recover(); v != nil {
			f, ok := v.(failure)
			if !ok {
				panic(v)
			}
			d, err = nil, f.e
		}
	}()
	for i, l := range p.lines {
		if !utf8.ValidString(l) {
			at := 0
			for at < len(l) {
				r, n := utf8.DecodeRuneInString(l[at:])
				if r == utf8.RuneError && n == 1 {
					break
				}
				at += n
			}
			p.lines[i] = strings.ToValidUTF8(l, "?")
			p.fail(i, at, "This is not UTF-8 text.", "Save the file as UTF-8.")
		}
		for at, r := range l {
			switch {
			case r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069:
				p.fail(i, at, fmt.Sprintf("A hidden sign (U+%04X) turns the order of the letters around, so the line can look different from what it says.", r), `Remove it, or write it visibly as "\u`+fmt.Sprintf("%04x", r)+`" in quotes.`)
			case r < 0x20 && r != '\t', r >= 0x7f && r < 0xa0, r == 0x2028, r == 0x2029, r == 0xfeff:
				p.fail(i, at, fmt.Sprintf("There is an invisible control sign (U+%04X) here.", r), "Remove it.")
			}
		}
	}
	if !p.next() {
		return &Doc{Root: &Node{Kind: Empty, Line: 1, Col: 1}, Tail: p.take()}, nil
	}
	if l := p.lines[p.i]; l == "---" || strings.HasPrefix(l, "--- ") {
		if l != "---" {
			p.fail(p.i, 4, "Text after --- is not read.", "Begin on the next line.")
		}
		p.i++
		if !p.next() {
			return &Doc{Root: &Node{Kind: Empty, Line: 1, Col: 1}, Tail: p.take()}, nil
		}
	}
	root := p.block(p.indent(), 0)
	if p.next() {
		p.fail(p.i, p.indent(), "This line stands further left than the lines above it.", "Give it the same number of spaces as its neighbours.")
	}
	return &Doc{Root: root, Tail: p.take()}, nil
}

func (p *parser) take() []string { t := p.pend; p.pend = nil; return t }

// next goes to the next line with content and collects comments and empty lines on the way.
func (p *parser) next() bool {
	for ; p.i < len(p.lines); p.i++ {
		t := strings.TrimLeft(p.lines[p.i], " \t")
		switch {
		case t == "":
			if n := len(p.pend); n > 0 && p.pend[n-1] == "" || p.i == len(p.lines)-1 {
				continue
			}
			p.pend = append(p.pend, "")
		case t[0] == '#':
			p.pend = append(p.pend, strings.TrimRight(t, " \t"))
		default:
			l := p.lines[p.i]
			if at := strings.IndexByte(l[:len(l)-len(t)], '\t'); at >= 0 {
				p.fail(p.i, at, "There is a tab at the beginning of the line.", "Use spaces, two for each step.")
			}
			if p.starts && (l == "---" || l == "..." || strings.HasPrefix(l, "--- ")) {
				p.fail(p.i, 0, "A second document begins here. A file holds one.", "Move it to a file of its own.")
			}
			p.starts = true
			return true
		}
	}
	return false
}

func (p *parser) indent() int {
	l := p.lines[p.i]
	return len(l) - len(strings.TrimLeft(l, " "))
}

func (p *parser) node(k Kind, line, at int) *Node {
	if p.nodes++; p.nodes > maxNodes {
		p.fail(line, at, fmt.Sprintf("The file has more than %d values.", maxNodes), "Split it.")
	}
	col := at + 1
	if line < len(p.lines) && at <= len(p.lines[line]) {
		col = utf8.RuneCountInString(p.lines[line][:at]) + 1
	}
	return &Node{Kind: k, Line: line + 1, Col: col}
}

func isItem(l string) bool { return l == "-" || strings.HasPrefix(l, "- ") }

// block reads the map or list whose lines begin at ind.
func (p *parser) block(ind, depth int) *Node {
	if depth > maxDepth {
		p.fail(p.i, ind, fmt.Sprintf("This is nested more than %d levels deep.", maxDepth), "")
	}
	l := p.lines[p.i]
	if isItem(l[ind:]) {
		return p.list(ind, depth)
	}
	n := p.node(Map, p.i, ind)
	seen := map[string]int{}
	for {
		key, at := p.key(ind)
		if was, twice := seen[key]; twice {
			p.fail(p.i, ind, fmt.Sprintf("“%s” stands here twice. The first one is on line %d.", key, was), "Keep one of them.")
		}
		seen[key] = p.i + 1
		pr := &Pair{Key: key, Line: p.i + 1, Col: utf8.RuneCountInString(p.lines[p.i][:ind]) + 1, Before: p.take()}
		n.Pairs = append(n.Pairs, pr)
		pr.Value, pr.After = p.value(at, ind, depth, true)
		pr.Before = append(pr.Before, pr.Value.inside...)
		if !p.next() || p.indent() < ind {
			return n
		}
		if p.indent() > ind {
			p.fail(p.i, p.indent(), fmt.Sprintf("This line has %d spaces, its neighbours have %d.", p.indent(), ind), "Line it up with them. A text over several lines needs a | after the colon.")
		}
		if isItem(p.lines[p.i][ind:]) {
			p.fail(p.i, ind, "A list entry stands among names here.", "Move the list below a name, two spaces further in.")
		}
	}
}

func (p *parser) list(ind, depth int) *Node {
	n := p.node(List, p.i, ind)
	for {
		it := &Item{Before: p.take()}
		n.Items = append(n.Items, it)
		l := p.lines[p.i]
		rest := strings.TrimLeft(l[ind+1:], " ")
		at := len(l) - len(rest)
		if rest != "" && rest[0] == '\t' {
			p.fail(p.i, at, "There is a tab after the dash.", "Use one space.")
		}
		if isItem(rest) || rest != "" && !strings.ContainsRune("\"'[{|>#&*!%@`", rune(rest[0])) && colon(rest) >= 0 || rest != "" && (rest[0] == '"' || rest[0] == '\'') && p.quotedKey(at) {
			// "- name: value": the dash counts as a space
			p.lines[p.i] = l[:ind] + " " + l[ind+1:]
			it.Value = p.block(at, depth+1)
		} else {
			it.Value, it.After = p.value(ind+1, ind, depth, false)
			it.Before = append(it.Before, it.Value.inside...)
		}
		if !p.next() || p.indent() < ind {
			return n
		}
		if p.indent() > ind {
			p.fail(p.i, p.indent(), fmt.Sprintf("This line has %d spaces, its neighbours have %d.", p.indent(), ind), "Line it up with them. A text over several lines needs a | after the dash.")
		}
		if !isItem(p.lines[p.i][ind:]) {
			return n
		}
	}
}

// colon finds the end of a plain name.
func colon(s string) int {
	for i := 0; i < len(s); i++ {
		if s[i] == '#' && i > 0 && s[i-1] == ' ' {
			return -1
		}
		if s[i] == ':' && (i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t') {
			return i
		}
	}
	return -1
}

func (p *parser) quotedKey(at int) bool {
	_, end := p.quoted(p.i, at)
	r := strings.TrimLeft(p.lines[p.i][end:], " ")
	return r == ":" || strings.HasPrefix(r, ": ")
}

// key reads the name at ind and returns the place behind its colon.
func (p *parser) key(ind int) (string, int) {
	l := p.lines[p.i]
	s := l[ind:]
	switch s[0] {
	case '"', '\'':
		k, end := p.quoted(p.i, ind)
		r := strings.TrimLeft(l[end:], " ")
		if r == "" || r[0] != ':' {
			p.fail(p.i, end, "A colon is missing after the name.", "Write name: value.")
		}
		return k, len(l) - len(r) + 1
	case '[', '{':
		p.fail(p.i, ind, "A name was expected here.", "Write name: value.")
	case '?', '&', '*', '!', '|', '>', '%', '@', '`':
		if s[0] != '?' || strings.HasPrefix(s, "? ") {
			p.special(p.i, ind, s)
		}
	}
	at := colon(s)
	if at < 0 {
		if i := strings.IndexByte(s, ':'); i > 0 && !strings.ContainsAny(s[:i], " /") {
			p.fail(p.i, ind+i+1, "A space is missing after the colon.", "Write "+cut(s[:i])+": "+cut(s[i+1:])+".")
		}
		p.fail(p.i, ind, "This line is neither “name: value” nor “- entry”.", "If it belongs to a text over several lines, put a | after the colon above and indent the text.")
	}
	k := strings.TrimRight(s[:at], " ")
	if k == "" {
		p.fail(p.i, ind, "The name before the colon is missing.", "")
	}
	if k == "<<" {
		p.fail(p.i, ind, "Merging with << is not supported.", "Write the values out, so that everybody sees what holds here.")
	}
	return k, ind + at + 1
}

func cut(s string) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > 24 {
		return string(r[:24]) + "…"
	}
	return string(r)
}

func (p *parser) special(line, at int, s string) {
	switch s[0] {
	case '&', '*':
		p.fail(line, at, "Anchors (&) and references (*) are not supported.", "Write the value out, or put quotes around the text.")
	case '!':
		p.fail(line, at, "Type marks (!) are not supported.", "Leave it out, or put quotes around the text.")
	case '?':
		p.fail(line, at, "Names over several lines (?) are not supported.", "Write name: value.")
	default:
		p.fail(line, at, fmt.Sprintf("A text cannot begin with %c here.", s[0]), "Put quotes around it.")
	}
}

// rest checks that only a comment follows and returns it.
func (p *parser) rest(line, at int) string {
	r := strings.TrimLeft(p.lines[line][at:], " \t")
	if r == "" {
		return ""
	}
	if r[0] != '#' || r == p.lines[line][at:] {
		p.fail(line, len(p.lines[line])-len(r), "Nothing was expected after the end of this value.", "Put quotes around the whole text.")
	}
	return strings.TrimRight(r, " \t")
}

// value reads what stands behind a colon or a dash and moves to the next line.
func (p *parser) value(at, ind, depth int, named bool) (*Node, string) {
	l := p.lines[p.i]
	r := strings.TrimLeft(l[at:], " ")
	at = len(l) - len(r)
	if r != "" && r[0] == '\t' {
		p.fail(p.i, at, "There is a tab here.", "Use a space.")
	}
	line := p.i
	if r == "" || r[0] == '#' && (at == 0 || l[at-1] == ' ') {
		after := strings.TrimRight(r, " \t")
		n := p.node(Empty, line, at)
		p.i++
		if !p.next() {
			return n, after
		}
		in := p.indent()
		if in > ind || named && in == ind && isItem(p.lines[p.i][in:]) {
			t := p.lines[p.i][in:]
			if !isItem(t) && colon(t) < 0 && !strings.ContainsRune("\"'", rune(t[0])) {
				if t[0] == '[' || t[0] == '{' {
					p.fail(p.i, in, "This bracket stands on a line of its own.", "Put it behind the colon.")
				}
				p.key(in)
			}
			return p.block(in, depth+1), after
		}
		return n, after
	}
	switch r[0] {
	case '|', '>':
		return p.literal(line, at, ind)
	case '"', '\'':
		n := p.node(Text, line, at)
		n.Style = r[0]
		v, end := p.quoted(line, at)
		n.Val = v
		after := p.rest(line, end)
		p.i++
		return n, after
	case '[', '{':
		if strings.HasPrefix(r, "{{") {
			p.fail(line, at, "A text that begins with {{ needs quotes.", `Write "`+cut(r)+`".`)
		}
		n, end := p.flow(at, depth+1)
		n.inside = p.take()
		after := p.rest(p.i, end)
		p.i++
		return n, after
	case '&', '*', '!', '%', '@', '`':
		p.special(line, at, r)
	case ',', ']', '}':
		p.fail(line, at, fmt.Sprintf("A text cannot begin with %c here.", r[0]), "Put quotes around it.")
	}
	if isItem(r) {
		p.fail(line, at, "A list begins on a line of its own.", "Move the dash to the next line, or write [one, two].")
	}
	n := p.node(Text, line, at)
	n.Val = r
	after := ""
	for i := 1; i < len(r); i++ {
		if r[i] == '#' && (r[i-1] == ' ' || r[i-1] == '\t') {
			n.Val, after = r[:i], strings.TrimRight(r[i:], " \t")
			break
		}
	}
	n.Val = strings.TrimRight(n.Val, " \t")
	if c := colon(n.Val); c >= 0 {
		p.fail(line, at+c, "A second colon stands in this text.", "Put quotes around the whole text.")
	}
	if strings.ContainsRune(n.Val, '\t') {
		p.fail(line, at+strings.IndexByte(n.Val, '\t'), "There is a tab in this text.", `Use a space, or write \t in "quotes".`)
	}
	p.i++
	return n, after
}

// literal reads a text over several lines.
func (p *parser) literal(line, at, ind int) (*Node, string) {
	l := p.lines[line]
	n := p.node(Text, line, at)
	n.Style = l[at]
	end, strip := at+1, false
	if end < len(l) && l[end] == '-' {
		strip = true
		end++
	}
	if end < len(l) && l[end] != ' ' {
		p.fail(line, end, fmt.Sprintf("After %c only a minus is understood.", l[at]), "To begin a text with this sign, put quotes around it.")
	}
	after := p.rest(line, end)
	in, body := -1, []string{}
	i := line + 1
	for ; i < len(p.lines); i++ {
		t := p.lines[i]
		s := len(t) - len(strings.TrimLeft(t, " "))
		if s == len(t) {
			body = append(body, t)
			continue
		}
		if s <= ind {
			break
		}
		if in < 0 {
			if t[s] == '\t' {
				p.fail(i, s, "There is a tab at the beginning of the text.", "Use spaces.")
			}
			in = s
		}
		if s < in {
			if t[s] == '#' {
				break
			}
			p.fail(i, s, fmt.Sprintf("This line has %d spaces, the text above began with %d.", s, in), "Give all lines of the text at least as many spaces as the first.")
		}
		body = append(body, t)
	}
	// empty lines at the end belong to what follows
	for len(body) > 0 && strings.TrimLeft(body[len(body)-1], " ") == "" {
		body = body[:len(body)-1]
		i--
	}
	p.i = i
	if in < 0 {
		p.fail(line, at, "The text after this sign is missing.", "Indent it by two spaces, on the next line.")
	}
	for k, b := range body {
		if len(b) >= in {
			body[k] = b[in:]
		} else {
			body[k] = ""
		}
	}
	if body[0] == "" || strings.TrimLeft(body[0], " ") == "" {
		p.fail(line+1, 0, "The text begins with an empty line.", "Begin with the first word.")
	}
	if n.Style == '|' {
		n.Val = strings.Join(body, "\n")
	} else {
		var b strings.Builder
		for k, t := range body {
			if t != "" && (t[0] == ' ' || t[0] == '\t') {
				p.fail(line+1+k, in, "Indented lines are joined differently by different programs after a >.", "Use | in place of >.")
			}
			switch {
			case k == 0:
			case t == "":
				b.WriteByte('\n')
			case body[k-1] != "":
				b.WriteByte(' ')
			}
			b.WriteString(t)
		}
		n.Val = b.String()
	}
	if !strip {
		n.Val += "\n"
	}
	return n, after
}

// quoted reads a text in quotes and returns the place behind it.
func (p *parser) quoted(line, at int) (string, int) {
	l := p.lines[line]
	q := l[at]
	var b strings.Builder
	for i := at + 1; i < len(l); i++ {
		c := l[i]
		if c == q {
			if q == '\'' && i+1 < len(l) && l[i+1] == q {
				b.WriteByte(q)
				i++
				continue
			}
			return b.String(), i + 1
		}
		if c != '\\' || q == '\'' {
			b.WriteByte(c)
			continue
		}
		i++
		if i == len(l) {
			break
		}
		if s, ok := escapes[l[i]]; ok {
			b.WriteString(s)
			continue
		}
		size := map[byte]int{'x': 2, 'u': 4, 'U': 8}[l[i]]
		if size == 0 {
			p.fail(line, i-1, fmt.Sprintf(`\%s has no meaning in "quotes".`, first(l[i:])), `Write \\ for a backslash, or use 'single quotes'.`)
		}
		if i+size >= len(l) {
			p.fail(line, i-1, "This sign is cut off.", "")
		}
		v, err := strconv.ParseUint(l[i+1:i+1+size], 16, 32)
		if err != nil || v > utf8.MaxRune || v >= 0xd800 && v < 0xe000 {
			p.fail(line, i-1, "This number does not stand for a sign.", "")
		}
		b.WriteRune(rune(v))
		i += size
	}
	p.fail(line, at, "The closing quote is missing on this line.", "For a text over several lines put a | after the colon and indent the text.")
	return "", 0
}

func first(s string) string { _, n := utf8.DecodeRuneInString(s); return s[:n] }

var escapes = map[byte]string{'\\': "\\", '"': "\"", '/': "/", 'n': "\n", 't': "\t", 'r': "\r", '0': "\x00", 'a': "\a", 'b': "\b", 'v': "\v", 'f': "\f", 'e': "\x1b", ' ': " ", 'N': "\u0085", '_': "\u00a0", 'L': "\u2028", 'P': "\u2029"}

// skip moves over spaces, line ends and comments inside brackets.
func (p *parser) skip(at int) int {
	for {
		l := p.lines[p.i]
		r := strings.TrimLeft(l[at:], " \t")
		at = len(l) - len(r)
		if r != "" && (r[0] != '#' || at > 0 && l[at-1] != ' ' && l[at-1] != '\t') {
			return at
		}
		if r != "" {
			p.pend = append(p.pend, strings.TrimRight(r, " \t"))
		}
		if p.i+1 >= len(p.lines) {
			p.fail(p.i, at, "The closing bracket is missing.", "")
		}
		p.i++
		at = 0
	}
}

// flow reads [one, two] and {name: value}. It leaves p.i on the line of the closing bracket.
func (p *parser) flow(at, depth int) (*Node, int) {
	if depth > maxDepth {
		p.fail(p.i, at, fmt.Sprintf("This is nested more than %d levels deep.", maxDepth), "")
	}
	open := p.lines[p.i][at]
	n := p.node(List, p.i, at)
	shut := byte(']')
	if open == '{' {
		n.Kind, shut = Map, '}'
	}
	n.Flow = true
	seen := map[string]bool{}
	held := p.take()
	defer func() { p.pend = append(held, p.pend...) }()
	at = p.skip(at + 1)
	for {
		if p.lines[p.i][at] == shut {
			return n, at + 1
		}
		line, from := p.i, at
		if open == '[' {
			v, end := p.flowValue(at, depth, false)
			n.Items = append(n.Items, &Item{Value: v})
			at = end
		} else {
			k, end := p.flowValue(at, depth, true)
			if k.Kind != Text || k.Val == "" {
				p.fail(line, from, "A name was expected here.", "Write {name: value}.")
			}
			if seen[k.Val] {
				p.fail(line, from, fmt.Sprintf("“%s” stands here twice.", k.Val), "Keep one of them.")
			}
			seen[k.Val] = true
			at = p.skip(end)
			if p.lines[p.i][at] != ':' {
				p.fail(p.i, at, "A colon with a space is missing after the name.", "Write {name: value}.")
			}
			pr := &Pair{Key: k.Val, Line: k.Line, Col: k.Col}
			at = p.skip(at + 1)
			if c := p.lines[p.i][at]; c == ',' || c == shut {
				pr.Value = p.node(Empty, p.i, at)
			} else {
				pr.Value, at = p.flowValue(at, depth, false)
			}
			n.Pairs = append(n.Pairs, pr)
		}
		at = p.skip(at)
		switch c := p.lines[p.i][at]; c {
		case ',':
			at = p.skip(at + 1)
			if p.lines[p.i][at] == ',' {
				p.fail(p.i, at, "Two commas stand here without anything between them.", "Remove one.")
			}
		case shut:
		default:
			p.fail(p.i, at, "A comma or the closing bracket is missing here.", "")
		}
	}
}

func (p *parser) flowValue(at, depth int, name bool) (*Node, int) {
	l := p.lines[p.i]
	switch c := l[at]; c {
	case '"', '\'':
		n := p.node(Text, p.i, at)
		n.Style = c
		v, end := p.quoted(p.i, at)
		n.Val = v
		return n, end
	case '[', '{':
		if strings.HasPrefix(l[at:], "{{") {
			p.fail(p.i, at, "A text with {{ needs quotes inside brackets.", "")
		}
		return p.flow(at, depth+1)
	case '&', '*', '!', '|', '>', '%', '@', '`', '?':
		p.special(p.i, at, l[at:])
	case ',', ':':
		p.fail(p.i, at, "Something is missing before this sign.", "")
	case ']', '}':
		p.fail(p.i, at, "This bracket closes nothing.", "")
	}
	if l[at] == '-' && (at+1 == len(l) || l[at+1] == ' ') {
		p.fail(p.i, at, "Inside brackets entries are separated by commas, without dashes.", "")
	}
	n := p.node(Text, p.i, at)
	end := at
	for ; end < len(l); end++ {
		c := l[end]
		if c == ',' || c == '[' || c == ']' || c == '{' || c == '}' || c == '#' && l[end-1] == ' ' {
			break
		}
		if c == ':' && (end+1 == len(l) || strings.IndexByte(" ,]}[{", l[end+1]) >= 0) {
			if !name {
				p.fail(p.i, end, "A colon stands in this text.", "Put quotes around the text, or write {name: value}.")
			}
			break
		}
		if c == '\t' {
			p.fail(p.i, end, "There is a tab in this text.", "Use a space.")
		}
	}
	if end < len(l) && (l[end] == '[' || l[end] == '{') {
		p.fail(p.i, end, "A bracket stands in the middle of this text.", "Put quotes around the text.")
	}
	n.Val = strings.TrimRight(l[at:end], " ")
	return n, end
}
