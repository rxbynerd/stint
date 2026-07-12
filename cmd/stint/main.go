// Command stint is the Equestrianism suite's cost reporter: it collects
// token usage and spend from LLM provider billing APIs, normalises the
// results, and writes one JSON file per UTC day.
package main

import (
	"fmt"
)

func main() {
	// The cobra command tree arrives with the cli package; until then the
	// binary only identifies itself so the scaffold builds and runs.
	fmt.Println("stint (dev)")
}
