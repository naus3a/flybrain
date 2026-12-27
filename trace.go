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

// path reports how many synapses separate two groups, and which neurons relay
// between them. Forward search from `from`, backward search from `to`; a neuron
// lies on a shortest path when its two distances add up to the shortest total.
func (b *Brain) path(fromExpr, toExpr string, maxHops, show int) {
	from, err := b.match(fromExpr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "#", err)
		return
	}
	to, err := b.match(toExpr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "#", err)
		return
	}
	if len(from) == 0 || len(to) == 0 {
		fmt.Fprintf(os.Stderr, "# path: %q -> %d neurons, %q -> %d neurons\n", fromExpr, len(from), toExpr, len(to))
		return
	}
	N := int32(len(b.ids))
	df, db := make([]int8, N), make([]int8, N)
	for i := range df {
		df[i], db[i] = -1, -1
	}

	frontier := append([]int32(nil), from...)
	for _, i := range frontier {
		df[i] = 0
	}
	for d := int8(1); d <= int8(maxHops) && len(frontier) > 0; d++ {
		var next []int32
		for _, p := range frontier {
			for k := b.rowPtr[p]; k < b.rowPtr[p+1]; k++ {
				if q := b.col[k]; df[q] < 0 {
					df[q] = d
					next = append(next, q)
				}
			}
		}
		frontier = next
	}

	for _, i := range to { // backward: scan edges, no reverse index needed
		db[i] = 0
	}
	for d := int8(1); d <= int8(maxHops); d++ {
		grew := false
		for p := int32(0); p < N; p++ {
			if db[p] >= 0 {
				continue
			}
			for k := b.rowPtr[p]; k < b.rowPtr[p+1]; k++ {
				if db[b.col[k]] == d-1 {
					db[p], grew = d, true
					break
				}
			}
		}
		if !grew {
			break
		}
	}

	D := maxHops + 1
	for i := int32(0); i < N; i++ {
		if df[i] >= 0 && db[i] >= 0 && int(df[i])+int(db[i]) < D && df[i]+db[i] > 0 {
			D = int(df[i]) + int(db[i])
		}
	}
	if D > maxHops {
		fmt.Fprintf(os.Stderr, "# path %q -> %q: no route within %d hops\n", fromExpr, toExpr, maxHops)
		return
	}
	on := func(i int32) bool { return df[i] >= 0 && db[i] >= 0 && int(df[i])+int(db[i]) == D }

	inw := make([]float32, N) // signed input each relay gets from the layer before it
	for p := int32(0); p < N; p++ {
		if !on(p) {
			continue
		}
		for k := b.rowPtr[p]; k < b.rowPtr[p+1]; k++ {
			if q := b.col[k]; on(q) && df[q] == df[p]+1 {
				inw[q] += b.w[k]
			}
		}
	}

	fmt.Fprintf(os.Stderr, "# path %q (%d) -> %q (%d): %d hops\n", fromExpr, len(from), toExpr, len(to), D)
	if D == 1 { // direct: there is no relay layer, so show the edges themselves
		type link struct {
			a, z int32
			w    float32
			n    int
		}
		var ls []link
		for p := int32(0); p < N; p++ {
			if df[p] != 0 || db[p] != 1 {
				continue
			}
			for k := b.rowPtr[p]; k < b.rowPtr[p+1]; k++ {
				if q := b.col[k]; db[q] == 0 {
					ls = append(ls, link{p, q, b.w[k], int(abs(b.w[k])/wSyn + 0.5)})
				}
			}
		}
		sort.Slice(ls, func(x, y int) bool { return abs(ls[x].w) > abs(ls[y].w) })
		fmt.Fprintf(os.Stderr, "# -- %d direct connections\n", len(ls))
		for _, l := range ls[:min(show, len(ls))] {
			sign := "exc"
			if l.w < 0 {
				sign = "INH"
			}
			fmt.Fprintf(os.Stderr, "#   %+7.1f mV %s %3d syn  %s\n#        -> %s\n", l.w, sign, l.n, b.label[l.a], b.label[l.z])
		}
		return
	}
	for h := 1; h < D; h++ {
		var layer []int32
		for i := int32(0); i < N; i++ {
			if on(i) && int(df[i]) == h {
				layer = append(layer, i)
			}
		}
		sort.Slice(layer, func(x, y int) bool { return abs(inw[layer[x]]) > abs(inw[layer[y]]) })
		fmt.Fprintf(os.Stderr, "# -- hop %d: %d neurons relay here\n", h, len(layer))
		for _, i := range layer[:min(show, len(layer))] {
			sign := "exc"
			if inw[i] < 0 {
				sign = "INH"
			}
			fmt.Fprintf(os.Stderr, "#   %+8.1f mV %s  %d %s\n", inw[i], sign, b.ids[i], b.label[i])
		}
	}
}
