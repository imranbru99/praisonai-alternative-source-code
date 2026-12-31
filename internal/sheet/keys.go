package sheet

import (
	"fmt"
	"sort"
	"strings"
)

// Key is one name a file may use. The checker, the documentation and the schema for editors all read this list.
type Key struct {
	Name, Type, Help string
	Must             bool
}

// Keys lists the names of every part of a file.
var Keys = map[string][]Key{
	"sheet": {
		{"sheet", "text", "The name of the sheet.", true},
		{"about", "text", "What it is for, for the people who read it.", false},
		{"inputs", "map:input", "What somebody fills in before a run.", false},
		{"model", "text", "The model connection for all agents that do not name their own.", false},
		{"limits", "one:limits", "What one run may use at most.", false},
		{"agents", "map:agent", "Who works here.", false},
		{"tasks", "map:task", "What is done. The order follows from what a task refers to.", true},
		{"result", "text", "The task whose result is the result of the run. Without it, the last one in the file.", false},
		{"tests", "map:test", "Examples that run without a model.", false},
	},
	"input": {
		{"type", "word:text|lines|number|date|yes-no|choice", "What may be filled in. Without it, a text.", false},
		{"ask", "text", "The question in the form.", false},
		{"default", "any", "The value when nothing is filled in.", false},
		{"choices", "list", "The answers of a choice.", false},
		{"max", "number:1-100000", "The most signs, 2000 without it. For a number, its largest value.", false},
		{"optional", "flag", "May stay empty.", false},
	},
	"limits": {
		{"cost", "money", "Dollars for one run. Needed as soon as a model is asked.", false},
		{"requests", "number:1-1000", "Requests to models in one run, 50 without it.", false},
		{"minutes", "number:1-240", "Time for one run, 15 without it.", false},
		{"at_once", "number:1-8", "Tasks at the same time, 3 without it.", false},
		{"prompt_bytes", "number:1000-400000", "The size of one request, 24000 without it. A larger one is not sent.", false},
	},
	"agent": {
		{"role", "text", "Who this is.", true},
		{"goal", "text", "What good work looks like here.", true},
		{"rules", "text", "What always holds for its answers.", false},
		{"model", "text", "Its own model connection.", false},
		{"tools", "list", "What it may use: " + strings.Join(ToolNames(), ", ") + ".", false},
		{"reads", "list", "The papers its tools may open.", false},
		{"hosts", "list", "The addresses its tool fetch may open, for example example.org.", false},
		{"requests", "number:1-20", "Requests for one answer when it has tools, 6 without it.", false},
		{"answer_tokens", "number:16-32000", "The longest answer in tokens, 1000 without it.", false},
		{"temperature", "decimal:0-2", "How much chance is in its answers. Without it, the service decides.", false},
	},
	"task": {
		{"agent", "text", "Who does it. Goes with do.", false},
		{"do", "text", "The assignment, with values in {{ }}.", false},
		{"use", "text", "A tool that runs without a model. Goes with with.", false},
		{"with", "map:any", "What the tool is given.", false},
		{"text", "text", "A text with values in {{ }}, put together without a model.", false},
		{"after", "list", "Tasks to wait for, when nothing of theirs is used.", false},
		{"when", "condition", "Without it, always. If it is not true, the task is skipped and its result is empty.", false},
		{"each", "reference", "Once for every line or row of this value, which is then called item.", false},
		{"most", "number:1-200", "The most entries of each. A longer list stops the run.", false},
		{"repeat", "one:repeat", "Several rounds, until it is good enough.", false},
		{"expect", "one:expect", "What the result has to be like.", false},
		{"tries", "number:1-3", "Requests until an answer passes expect, 1 without it.", false},
		{"cache", "flag", "Use the earlier answer when exactly the same is asked again.", false},
		{"save", "text", "Keep the result as a file of the run, for example digest.md.", false},
	},
	"repeat": {
		{"until", "condition", "When to stop. result is the newest result.", true},
		{"most", "number:2-10", "The most rounds.", true},
	},
	"expect": {
		{"as", "word:text|lines|number|json|table", "The form of the result. Without it, a text.", false},
		{"fields", "map:any", "Names and types (text, number, yes-no, list) for json, or the columns of a table.", false},
		{"min_words", "number:1-20000", "At least so many words.", false},
		{"max_words", "number:1-20000", "At most so many words.", false},
		{"min_lines", "number:1-20000", "At least so many lines, or rows of a table.", false},
		{"max_lines", "number:1-20000", "At most so many lines, or rows of a table.", false},
		{"contains", "list", "Texts that have to be in it. Capital letters make no difference.", false},
		{"lacks", "list", "Texts that must not be in it.", false},
		{"numbers_from", "list", "Every number in it has to occur in the results of these tasks or in inputs.", false},
		{"holds", "condition", "A comparison with result or count, for example result <= 100.", false},
	},
	"test": {
		{"inputs", "map:any", "What is filled in.", false},
		{"papers", "map:any", "The papers of this test, with their content.", false},
		{"pages", "map:any", "What fetch finds at an address in this test.", false},
		{"answers", "map:any", "What the model answers for a task, one after the other.", false},
		{"expect", "map:outcome", "What has to come out, for each task.", true},
	},
	"outcome": {
		{"skipped", "flag", "The task has to be skipped, or not.", false},
		{"failed", "flag", "The task has to fail, or not.", false},
		{"requests", "number:0-1000", "Exactly so many requests to the model.", false},
		{"equals", "text", "Exactly this result.", false},
		{"contains", "list", "Texts that have to be in the result.", false},
		{"lacks", "list", "Texts that must not be in it.", false},
	},
}

// Tool is something a task or an agent can use. None of them runs commands or code.
type Tool struct {
	Name, Help string
	Args       []Key
	Papers     bool // opens papers
	Net        bool // opens addresses
}

// Tools lists all tools.
var Tools = []Tool{
	{"read_text", "Reads a paper as text.", []Key{{"paper", "paper", "The name of the paper.", true}, {"from_line", "number:1-1000000", "The first line to read.", false}, {"lines", "number:1-100000", "How many lines.", false}}, true, false},
	{"read_table", "Reads a paper with rows and columns, whole or in part.", append([]Key{{"paper", "paper", "The name of the paper.", true}}, view...), true, false},
	{"filter_table", "Takes rows and columns out of a table.", append([]Key{{"table", "template", "The table, for example the result of a task.", true}}, view...), false, false},
	{"total", "Sums up a column, for all rows or for each group.", []Key{{"table", "template", "The table.", true}, {"column", "text", "The column with the numbers.", false}, {"how", "word:" + strings.Join(Hows, "|"), "What to work out.", true}, {"by", "text", "One result for each value of this column.", false}}, false, false},
	{"calculate", "Works out + - * / and brackets with exact decimals.", []Key{{"expression", "sum", "For example (tasks.total.result + 5) / 60.", true}, {"round", "number:0-20", "Decimal places.", false}}, false, false},
	{"fetch", "Reads a public page.", []Key{{"url", "url", "An https address. The host has to be written out.", true}}, false, true},
}

var view = []Key{
	{"columns", "list", "Only these columns, in this order.", false},
	{"where", "rows", "Only rows for which this is true, for example minutes > 10. Write [two words] for a column with a space.", false},
	{"sort", "text", "A column, or column desc for the largest first.", false},
	{"limit", "number:1-50000", "The most rows.", false},
}

// ToolNames lists the names of the tools.
func ToolNames() []string {
	return []string{"read_text", "read_table", "filter_table", "total", "calculate", "fetch"}
}

// ToolNamed finds a tool.
func ToolNamed(n string) *Tool {
	for i := range Tools {
		if Tools[i].Name == n {
			return &Tools[i]
		}
	}
	return nil
}

func names(ks []Key) []string {
	out := []string{}
	for _, k := range ks {
		out = append(out, k.Name)
	}
	return out
}

// distance counts the letters to change between two words.
func distance(a, b string) int {
	x, y := []rune(strings.ToLower(a)), []rune(strings.ToLower(b))
	if len(x) > 60 || len(y) > 60 {
		return 99
	}
	row := make([]int, len(y)+1)
	for j := range row {
		row[j] = j
	}
	var before []int
	for i := 1; i <= len(x); i++ {
		now := make([]int, len(y)+1)
		now[0] = i
		for j := 1; j <= len(y); j++ {
			c := 1
			if x[i-1] == y[j-1] {
				c = 0
			}
			now[j] = min(row[j]+1, now[j-1]+1, row[j-1]+c)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				now[j] = min(now[j], before[j-2]+1)
			}
		}
		before, row = row, now
	}
	return row[len(y)]
}

// choose suggests the nearest name, or lists what there is.
func choose(word string, all []string) string {
	best, at := "", 99
	for _, a := range all {
		if d := distance(word, a); d < at {
			best, at = a, d
		}
	}
	if best != "" && at <= max(1, len([]rune(best))/3) {
		return fmt.Sprintf("Did you mean “%s”?", best)
	}
	if len(all) == 0 {
		return ""
	}
	s := append([]string{}, all...)
	sort.Strings(s)
	if len(s) > 14 {
		s = append(s[:14], "…")
	}
	return "There is: " + strings.Join(s, ", ") + "."
}
