package crew

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/imranbru99/praisonai-alternative-source-code/examples"
	"github.com/imranbru99/praisonai-alternative-source-code/internal/sheet"
)

func example(t *testing.T, n string) string {
	b, err := examples.FS.ReadFile(n)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The examples are checked, are already in their one form and pass their own tests.
func TestExamples(t *testing.T) {
	all, _ := fs.Glob(examples.FS, "*.yaml")
	if len(all) < 4 {
		t.Fatal(all)
	}
	for _, n := range all {
		text := example(t, n)
		s, finds := sheet.Parse(text)
		if len(finds) > 0 {
			t.Fatal(n, finds)
		}
		if out, _ := sheet.Format(text); out != text {
			a, b := strings.Split(text, "\n"), strings.Split(out, "\n")
			for i := range a {
				if i >= len(b) || a[i] != b[i] {
					t.Errorf("%s:%d is %q, the formatter writes %q", n, i+1, a[i], b[min(i, len(b)-1)])
					break
				}
			}
		}
		if len(s.Tests) == 0 {
			t.Error(n, "has no tests")
		}
		for _, x := range s.Tests {
			if r := Try(t.Context(), s, x, "2026-05-11", nil); !r.OK {
				t.Errorf("%s, %s: %v", n, x.Name, r.Problems)
			}
		}
	}
}
