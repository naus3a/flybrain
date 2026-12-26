package main

// upstream / downstream: who drives a group of neurons, and who it drives.
// Pure connectome lookups, no simulation — use them to find out why something
// never fires, or what a sensory class actually reaches.

import (
	"fmt"
	"os"
	"sort"
)

func (b *Brain) trace(up bool, expr string, n int) {
	ns, err := b.match(expr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "#", err)
		return
	}
	if len(ns) == 0 {
		fmt.Fprintf(os.Stderr, "# %s -> 0 neurons\n", expr)
		return
	}
	in := make([]bool, len(b.ids))
	for _, i := range ns {
		in[i] = true
	}
	tot := map[int32]float32{} // partner -> summed signed weight onto/from the group
	syn := map[int32]int{}
	for p := int32(0); p < int32(len(b.ids)); p++ {
		for k := b.rowPtr[p]; k < b.rowPtr[p+1]; k++ {
			q := b.col[k]
			var other int32 = -1
			if up && in[q] && !in[p] {
				other = p
			} else if !up && in[p] && !in[q] {
				other = q
			}
			if other < 0 {
				continue
			}
			tot[other] += b.w[k]
			syn[other]++
		}
	}
	part := make([]int32, 0, len(tot))
	for i := range tot {
		part = append(part, i)
	}
	sort.Slice(part, func(x, y int) bool { return abs(tot[part[x]]) > abs(tot[part[y]]) })
	dir := "downstream of"
	if up {
		dir = "upstream of"
	}
	fmt.Fprintf(os.Stderr, "# %s %q (%d neurons): %d direct partners\n", dir, expr, len(ns), len(part))
	for _, i := range part[:min(n, len(part))] {
		sign := "exc"
		if tot[i] < 0 {
			sign = "INH"
		}
		fmt.Fprintf(os.Stderr, "# %+8.1f mV %s %3d syn  %d %s\n", tot[i], sign, syn[i], b.ids[i], b.label[i])
	}
}
