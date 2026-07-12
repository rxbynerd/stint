// Command stint is the Equestrianism suite's cost reporter: it collects
// token usage and spend from LLM provider billing APIs, normalises the
// results, and writes one JSON file per UTC day.
package main

import (
	"os"

	"github.com/rxbynerd/stint/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
