// Package examples holds the sheets and papers of an invented harbour office. The demo, the tests and the README use them.
package examples

import "embed"

//go:embed *.yaml *.csv *.md
var FS embed.FS
