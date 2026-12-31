package yam

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func same(a, b *Node) string {
	if a.Kind != b.Kind {
		return fmt.Sprintf("kind %d and %d on line %d and %d", a.Kind, b.Kind, a.Line, b.Line)
	}
	if a.Val != b.Val {
		return fmt.Sprintf("%q and %q", a.Val, b.Val)
	}
	if len(a.Items) != len(b.Items) || len(a.Pairs) != len(b.Pairs) {
		return "number of entries"
	}
	for i := range a.Items {
		if s := same(a.Items[i].Value, b.Items[i].Value); s != "" {
			return s
		}
	}
	for i := range a.Pairs {
		if a.Pairs[i].Key != b.Pairs[i].Key {
			return fmt.Sprintf("key %q and %q", a.Pairs[i].Key, b.Pairs[i].Key)
		}
		if s := same(a.Pairs[i].Value, b.Pairs[i].Value); s != "" {
			return s
		}
	}
	return ""
}

func comments(d *Doc) (out []string) {
	add := func(cs ...string) {
		for _, c := range cs {
			if c != "" {
				out = append(out, c)
			}
		}
	}
	var walk func(*Node)
	walk = func(n *Node) {
		for _, it := range n.Items {
			add(it.Before...)
			add(it.After)
			walk(it.Value)
		}
		for _, p := range n.Pairs {
			add(p.Before...)
			add(p.After)
			walk(p.Value)
		}
	}
	walk(d.Root)
	add(d.Tail...)
	slices.Sort(out)
	return out
}

func TestRefused(t *testing.T) {
	deep := ""
	for i := range 20 {
		deep += strings.Repeat("  ", i) + "a:\n"
	}
	for src, want := range map[string]string{
		"a: &x 1\nb: *x":                 "line 1, column 4: Anchors",
		"b: *x":                          "line 1, column 4: Anchors",
		"a: 1\nb: 2\na: 3":               "line 3, column 1: “a” stands here twice. The first one is on line 1.",
		"a: {x: 1, x: 2}":                "line 1, column 11: “x” stands here twice",
		"a:\n\tb: 1":                     "line 2, column 1: There is a tab",
		"a: 1\n---\nb: 2":                "line 2, column 1: A second document",
		"a: 1\n...\n":                    "line 2, column 1: A second document",
		"a: !!python/object:os.system x": "line 1, column 4: Type marks",
		"a:\n  <<: {b: 1}":               "line 2, column 3: Merging",
		"a: b: c":                        "line 1, column 5: A second colon",
		"a:b":                            "line 1, column 3: A space is missing after the colon. Write a: b.",
		"a: x\n  more":                   "line 2, column 3: This line has 2 spaces, its neighbours have 0.",
		"a: \"x":                         "line 1, column 4: The closing quote",
		"a: \"\\q\"":                     "line 1, column 5: \\q has no meaning",
		"a: [1, 2":                       "The closing bracket is missing",
		"a: [1 2]]":                      "line 1, column 9: Nothing was expected",
		"a: {{ inputs.x }}":              "line 1, column 4: A text that begins with {{ needs quotes.",
		"a: - b":                         "line 1, column 4: A list begins",
		"a: |\nb: 1":                     "line 1, column 4: The text after this sign is missing",
		"a: |+\n  b":                     "line 1, column 5: After | only a minus",
		"a: \x01":                        "line 1, column 4: There is an invisible control sign (U+0001)",
		"é: \u202egnp.exe":               "line 1, column 4: A hidden sign (U+202E)",
		"é: \xff":                        "line 1, column 4: This is not UTF-8",
		"just words":                     "line 1, column 1: This line is neither",
		deep:                             "nested more than 12",
		"a: " + strings.Repeat("[", 100): "nested more than 12",
		strings.Repeat("x", MaxBytes+1):  "At most 262144 are read",
		"a: [" + strings.Repeat("1,", 9000) + "1]": "more than 8000 values",
		"a: %x":                  "cannot begin with %",
		"? a\n: b":               "Names over several lines",
		"  a: 1\nb: 2":           "stands further left",
		"a:\n  - 1\n  b: 2":      "line 3",
		"a: 'x' y":               "line 1, column 8: Nothing was expected",
		"a: \"\\ud800\"":         "does not stand for a sign",
		"a: >\n  b\n    c":       "line 3, column 3: Indented lines are joined differently",
		"a: |\n    b\n  c\nd: 1": "line 3, column 3: This line has 2 spaces, the text above began with 4.",
	} {
		_, err := Parse(src)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %s", cut(src), err, want)
		}
	}
}

func TestRead(t *testing.T) {
	d, err := Parse("\ufeff# top\r\n---\r\na: no # not a yes\r\nb: 007\r\nc:\r\n- x: 1\r\n  y: \"\\u0041\\n\"\r\n-   - deep\r\n    - 'it''s'\r\nd: |\r\n  one\r\n\r\n   two # text\r\ne: >-\r\n  one\r\n  two\r\n\r\n  three\r\nf: [a, \"b, c\", {k: v}]\r\n'g h': http://x.y/z#w\r\n")
	if err != nil {
		t.Fatal(err)
	}
	r := d.Root
	c := r.Get("c")
	if r.Get("a").Val != "no" || r.Get("b").Val != "007" || c.Items[0].Value.Get("y").Val != "A\n" || c.Items[1].Value.Items[1].Value.Val != "it's" || r.Get("d").Val != "one\n\n two # text\n" || r.Get("e").Val != "one two\nthree" || r.Get("f").Items[1].Value.Val != "b, c" || r.Get("f").Items[2].Value.Get("k").Val != "v" || r.Get("g h").Val != "http://x.y/z#w" {
		t.Fatal(Format(d))
	}
}

func TestFormat(t *testing.T) {
	src := "# head\n\nname:   x\n# about tasks\ntasks:   # here\n- a:   1 # one\n  # inner\n  b: no\n\n\n\n- # odd\n  # first\n  c: [ 1,\n   2 # two\n   ]\nlast: >\n  some words\n  go on\n# end\n"
	want := "# head\n\nname: x\n\n# about tasks\ntasks:  # here\n  - a: \"1\"  # one\n    # inner\n    b: \"no\"\n\n  # first\n  # two\n  -  # odd\n    c: [\"1\", \"2\"]\n\nlast: >\n  some words go on\n# end\n"
	d, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	got := Format(d)
	d2, err := Parse(got)
	if err != nil {
		t.Fatalf("%v\n%s", err, got)
	}
	if s := same(d.Root, d2.Root); s != "" {
		t.Fatal(s)
	}
	if again := Format(d2); again != got {
		t.Fatalf("twice is different:\n%s\n---\n%s", got, again)
	}
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// Random files: formatting keeps values and comments, twice changes nothing, and another reader sees the same texts.
func TestRandomFiles(t *testing.T) {
	r := rand.New(rand.NewSource(11))
	words := []string{"no", "on", "a b", "x: y", "#", "a #b", "007", "1e3", "12:30", "2026-01-02", "", " ", " lead", "trail ", "{{ inputs.x }}", "[", "- a", "-", "é", "אבג", "İ", "\"", "'", "\\", "a\nb", "a\nb\n", "\n", "a\n\nb", " a\nb", "a\n b", "a\n ", "a\n\n", "tab\there", "null", "~", "=", "<<", "%", "@x", "a,b", "a]b", "\u202e", "\u0085", "\u200f", "🚢", "?", "? x", ":", "a:", "a:b", "---", "...", "|", ">", "+1", ".5", "0x1F", "one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen"}
	var node func(int) *Node
	com := func() (b []string, a string) {
		if r.Intn(4) == 0 {
			b = append(b, "")
		}
		if r.Intn(4) == 0 {
			b = append(b, fmt.Sprintf("# c%d", r.Intn(1e6)))
		}
		if r.Intn(6) == 0 {
			b = append(b, "")
		}
		if r.Intn(5) == 0 {
			a = fmt.Sprintf("# t%d", r.Intn(1e6))
		}
		return
	}
	node = func(d int) *Node {
		k := r.Intn(4)
		if d > 4 || k < 2 && d > 0 {
			v := &Node{Kind: Text, Val: words[r.Intn(len(words))], Style: []byte{0, '"', '|', '>'}[r.Intn(4)]}
			return v
		}
		n := &Node{Kind: List, Flow: r.Intn(3) == 0}
		if k%2 == 0 || d == 0 {
			n.Kind = Map
		}
		for i := range r.Intn(4) + 1 {
			b, a := com()
			v := node(d + 1)
			if n.Flow && d > 0 {
				b, a = nil, ""
			}
			if n.Kind == Map {
				n.Pairs = append(n.Pairs, &Pair{Key: fmt.Sprint(words[r.Intn(len(words))], i), Before: b, After: a, Value: v})
			} else {
				n.Items = append(n.Items, &Item{Before: b, After: a, Value: v})
			}
		}
		return n
	}
	texts := []string{}
	for i := range 6000 {
		d := &Doc{Root: node(0)}
		d.Root.Flow = false
		had := comments(d)
		out := Format(d)
		d2, err := Parse(out)
		if err != nil {
			t.Fatalf("%v in\n%s", err, out)
		}
		if s := same(d.Root, d2.Root); s != "" {
			t.Fatalf("%s in\n%s", s, out)
		}
		if got := comments(d2); !slices.Equal(got, had) {
			t.Fatalf("comments %v became %v in\n%s", had, got, out)
		}
		if again := Format(d2); again != out {
			t.Fatalf("not stable:\n%s\n----\n%s", out, again)
		}
		if i < 1500 {
			texts = append(texts, out, dump(d2.Root))
		}
	}
	if exec.Command("python3", "-c", "import yaml").Run() != nil {
		t.Log("no second reader on this computer")
		return
	}
	f := t.TempDir() + "/x"
	if err := os.WriteFile(f, []byte(strings.Join(texts, "\x1d")), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("python3", "-I", "-c", `
import sys,yaml
def dump(v):
    if isinstance(v,dict): return '{'+''.join(dump(k)+'='+dump(x)+';' for k,x in v.items())+'}'
    if isinstance(v,list): return '['+''.join(dump(x)+';' for x in v)+']'
    assert v is None or isinstance(v,str), (type(v),v)
    return '"'+(v or '')+'"'
p=open(sys.argv[1],encoding='utf-8',newline='').read().split('\x1d')
for a,b in zip(p[::2],p[1::2]):
    if '\u2028' in a: continue
    got=dump(yaml.safe_load(a))
    if got!=b: print(a,got,b,sep='\n---\n'); sys.exit(1)
print('same',len(p)//2)`, f).CombinedOutput()
	if err != nil {
		t.Fatalf("another reader understands something else:\n%s", out)
	}
	t.Logf("%s", out)
}

func dump(n *Node) string {
	switch n.Kind {
	case Map:
		s := "{"
		for _, p := range n.Pairs {
			s += "\"" + p.Key + "\"=" + dump(p.Value) + ";"
		}
		return s + "}"
	case List:
		s := "["
		for _, i := range n.Items {
			s += dump(i.Value) + ";"
		}
		return s + "]"
	}
	return "\"" + n.Val + "\""
}

// Whatever is typed, the reader answers with a file or with a mistake that has a place.
func FuzzParse(f *testing.F) {
	for _, s := range []string{"a: 1\n", "a:\n- b: |\n    x\n  c: [1, {d: e}]\n# z\n", "\"a\": 'b' # c\n", "a: >\n  x\n\n  y\n", "- - a\n  - b\n", "a: {b: }\n", "a:\n  # x\n"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		d, err := Parse(s)
		if err != nil {
			e := err.(*Error)
			if e.Line < 1 || e.Col < 1 || e.Line > strings.Count(s, "\n")+2 {
				t.Fatal(e)
			}
			return
		}
		had := comments(d)
		out := Format(d)
		d2, err := Parse(out)
		if err != nil {
			t.Fatalf("%v: %q became %q", err, s, out)
		}
		if x := same(d.Root, d2.Root); x != "" {
			t.Fatalf("%s: %q became %q", x, s, out)
		}
		if got := comments(d2); !slices.Equal(got, had) {
			t.Fatalf("comments %q became %q", had, got)
		}
		if again := Format(d2); again != out {
			t.Fatalf("not stable %q %q", out, again)
		}
	})
}
