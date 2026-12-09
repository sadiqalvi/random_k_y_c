package contracts

import (
	"embed"
	"fmt"
	"sort"
)

//go:embed *.json
var files embed.FS

var baseline = func() *Set {
	entries, err := files.ReadDir(".")
	if err != nil {
		panic(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	var raw [][]byte
	for _, n := range names {
		b, err := files.ReadFile(n)
		if err != nil {
			panic(err)
		}
		raw = append(raw, b)
	}
	s, err := Decode(raw...)
	if err != nil {
		panic(fmt.Sprintf("invalid embedded CDC contracts: %v", err))
	}
	return s
}()

// Baseline is the reviewed contracts shipped with the binary. They are checked
// against the shipped map by tests (TestCDCMapV2Contract), not at start: a map
// the repair agent released is read with the contracts as they are.
func Baseline() *Set { return baseline }
