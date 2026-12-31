package yam

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const width = 92

// Format writes a file in its one agreed form. Comments, names and their order stay.
func Format(d *Doc) string {
	w := &writer{}
	if d.Root.Kind != Empty {
		w.block(d.Root, 0, true)
	}
	tail := trim(d.Tail)
	if len(tail) > 0 && d.Root.Kind != Empty && d.Tail[0] == "" {
		w.b.WriteByte('\n')
	}
	for _, c := range tail {
		w.b.WriteString(c + "\n")
	}
	return w.b.String()
}

type writer struct{ b strings.Builder }

// trim removes empty lines at both ends and doubles in between.
func trim(cs []string) []string {
	out := []string{}
	for _, c := range cs {
		if c == "" && (len(out) == 0 || out[len(out)-1] == "") {
			continue
		}
		out = append(out, c)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

// above writes the comments of an entry. space asks for an empty line in front of them.
func (w *writer) above(cs []string, pad string, space, last bool) {
	if space {
		w.b.WriteByte('\n')
	}
	t := trim(cs)
	for _, c := range t {
		if c == "" {
			w.b.WriteByte('\n')
		} else {
			w.b.WriteString(pad + c + "\n")
		}
	}
	if last && len(t) > 0 && cs[len(cs)-1] == "" {
		w.b.WriteByte('\n') // a comment that stands apart stays apart
	}
}

func (w *writer) block(n *Node, ind int, top bool) {
	pad := strings.Repeat(" ", ind)
	if n.Kind == List {
		for i, it := range n.Items {
			cs := it.Before
			first := it.Value
			for (first.Kind == Map || first.Kind == List) && !oneLine(first, ind+2) {
				// comments above the first name of an entry move above its dash
				if first.Kind == Map {
					cs = append(append([]string{}, cs...), first.Pairs[0].Before...)
					first.Pairs[0].Before = nil
					break
				}
				cs = append(append([]string{}, cs...), first.Items[0].Before...)
				first.Items[0].Before = nil
				first = first.Items[0].Value
			}
			w.above(cs, pad, i > 0 && len(cs) > 0 && cs[0] == "", true)
			w.b.WriteString(pad + "-")
			v := it.Value
			if (v.Kind == Map || v.Kind == List) && !oneLine(v, ind+2) {
				if it.After != "" {
					w.b.WriteString("  " + it.After + "\n")
					w.block(v, ind+2, false)
					continue
				}
				sub := &writer{}
				sub.block(v, ind+2, false)
				w.b.WriteString(sub.b.String()[ind+1:])
				continue
			}
			w.value(v, it.After, ind)
		}
		return
	}
	before := false
	for i, p := range n.Pairs {
		big := top && long(p)
		w.above(p.Before, pad, i > 0 && (before || big || len(p.Before) > 0 && p.Before[0] == ""), true)
		w.b.WriteString(pad + key(p.Key) + ":")
		before = big
		v := p.Value
		if (v.Kind == Map || v.Kind == List) && !oneLine(v, ind+utf8.RuneCountInString(p.Key)+2) {
			if p.After != "" {
				w.b.WriteString("  " + p.After)
			}
			w.b.WriteByte('\n')
			w.block(v, ind+2, false)
			continue
		}
		w.value(v, p.After, ind)
	}
}

// long reports whether an entry takes several lines. Such entries stand apart at the top of a file.
func long(p *Pair) bool {
	v := p.Value
	switch v.Kind {
	case Map, List:
		return !oneLine(v, utf8.RuneCountInString(p.Key)+2)
	}
	return strings.Contains(v.Val, "\n") || v.Style == '>'
}

func key(k string) string {
	if safe(k, false) && !ambiguous(k) && !strings.ContainsRune(k, ':') {
		return k
	}
	return quote(k)
}

// value writes a text or a list in brackets behind a colon or a dash.
func (w *writer) value(v *Node, after string, ind int) {
	if after != "" {
		after = "  " + after
	}
	switch v.Kind {
	case Empty:
		w.b.WriteString(after + "\n")
		return
	case List, Map:
		w.b.WriteString(" " + flow(v) + after + "\n")
		return
	}
	pad := strings.Repeat(" ", ind+2)
	if strings.Contains(v.Val, "\n") || v.Style == '>' {
		body, strip := strings.CutSuffix(v.Val, "\n")
		sign := ""
		if !strip {
			sign = "-"
		}
		if v.Style == '>' && foldable(body) {
			w.b.WriteString(" >" + sign + after + "\n")
			for _, l := range wrap(body, max(40, width-ind-2)) {
				w.b.WriteString(pad + l + "\n")
			}
			return
		}
		if strings.Contains(v.Val, "\n") && blockable(body) {
			w.b.WriteString(" |" + sign + after + "\n")
			for _, l := range strings.Split(body, "\n") {
				if l != "" {
					l = pad + l
				}
				w.b.WriteString(l + "\n")
			}
			return
		}
	}
	w.b.WriteString(" " + Scalar(v, false) + after + "\n")
}

func foldable(s string) bool {
	return s != "" && !strings.ContainsAny(s, "\n\t") && s == strings.Join(strings.Split(s, " "), " ") && !strings.Contains(s, "  ") && strings.Trim(s, " ") == s && printable(s)
}

func wrap(s string, n int) []string {
	out, line := []string{}, ""
	for _, w := range strings.Split(s, " ") {
		if line != "" && utf8.RuneCountInString(line)+1+utf8.RuneCountInString(w) > n {
			out, line = append(out, line), ""
		}
		if line != "" {
			line += " "
		}
		line += w
	}
	return append(out, line)
}

func blockable(s string) bool {
	ls := strings.Split(s, "\n")
	blank := func(l string) bool { return strings.Trim(l, " ") == "" }
	if blank(ls[0]) || ls[0][0] == ' ' || ls[0][0] == '\t' || blank(ls[len(ls)-1]) {
		return false
	}
	for _, l := range ls {
		if l != "" && blank(l) || !printable(l) {
			return false
		}
	}
	return true
}

func printable(s string) bool {
	for _, r := range s {
		if r != '\t' && (r < 0x20 || r >= 0x7f && r < 0xa0 || r == 0x2028 || r == 0x2029 || r == 0xfeff || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069) {
			return false
		}
	}
	return true
}

// Scalar writes a text on one line, with quotes where it needs them.
func Scalar(v *Node, inside bool) string {
	if v.Kind == Empty {
		return ""
	}
	if v.Raw && v.Style == 0 {
		return v.Val
	}
	if safe(v.Val, inside) && !ambiguous(v.Val) {
		return v.Val
	}
	return quote(v.Val)
}

func safe(s string, inside bool) bool {
	if s == "" || strings.TrimSpace(s) != s || !printable(s) || strings.ContainsRune(s, '\t') {
		return false
	}
	if strings.IndexByte("-?:,[]{}#&*!|>'\"%@`=", s[0]) >= 0 {
		return false
	}
	if strings.Contains(s, ": ") || strings.HasSuffix(s, ":") || strings.Contains(s, " #") {
		return false
	}
	return !inside || !strings.ContainsAny(s, ",[]{}:")
}

var ambiguousForm = regexp.MustCompile(`(?i)^(~|null|true|false|yes|no|on|off|y|n|<<|\.{3}|-{3}|[-+]?\.(inf|nan)|\.(inf|nan)|[-+]?(\d[\d_]*)?\.?[\d_]*(e[-+]?\d+)?|0x[0-9a-f_]+|0o?[0-7_]+|0b[01_]+|[-+]?\d[\d_]*(:[0-5]?\d)+(\.\d*)?|\d{4}-\d{1,2}-\d{1,2}([Tt ].*)?)$`)

// ambiguous finds texts that other programs take for a number, a date or a yes.
func ambiguous(s string) bool { return ambiguousForm.MatchString(s) }

func quote(s string) string {
	odd := func(r rune) bool { return r == '\'' || r != ' ' && !unicode.IsPrint(r) || !printable(string(r)) }
	if strings.ContainsAny(s, "\"\\") && !strings.ContainsFunc(s, odd) {
		return "'" + s + "'" // easier to read than a backslash before each quote
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteString(`\` + string(r))
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case !printable(string(r)) || r != ' ' && !unicode.IsPrint(r) && !unicode.Is(unicode.Cf, r) && !unicode.Is(unicode.Co, r):
			if r > 0xffff {
				fmt.Fprintf(&b, `\U%08x`, r)
			} else {
				fmt.Fprintf(&b, `\u%04x`, r)
			}
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// oneLine reports whether a list stays in brackets behind something that takes at characters.
func oneLine(n *Node, at int) bool {
	if n.Kind == List && len(n.Items) == 0 || n.Kind == Map && len(n.Pairs) == 0 {
		return true
	}
	if !n.Flow || !simple(n, 0) {
		return false
	}
	return at+1+utf8.RuneCountInString(flow(n)) <= width
}

func simple(n *Node, depth int) bool {
	if depth > 2 {
		return false
	}
	for _, it := range n.Items {
		if len(it.Before) > 0 || it.After != "" || strings.Contains(it.Value.Val, "\n") || it.Value.Kind > Text && !simple(it.Value, depth+1) {
			return false
		}
	}
	for _, p := range n.Pairs {
		if len(p.Before) > 0 || p.After != "" || strings.Contains(p.Value.Val, "\n") || p.Value.Kind > Text && !simple(p.Value, depth+1) {
			return false
		}
	}
	return true
}

func flow(n *Node) string {
	parts := []string{}
	if n.Kind == List {
		for _, it := range n.Items {
			parts = append(parts, inner(it.Value))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	for _, p := range n.Pairs {
		k := key(p.Key)
		if !safe(p.Key, true) && k[0] != '"' {
			k = quote(p.Key)
		}
		if v := inner(p.Value); v != "" {
			k += ": " + v
		} else {
			k += ":"
		}
		parts = append(parts, k)
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

func inner(n *Node) string {
	if n.Kind > Text {
		return flow(n)
	}
	return Scalar(n, true)
}
