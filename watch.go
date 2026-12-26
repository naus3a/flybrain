package main

// Motor readout for bodies: named groups of neurons whose spike counts are
// reported every window, one line per group on stdout:
//
//	W <t_ms> <name> <spikes in window>
//
// e.g. "watch turnL DNa02.*left" then read "W 1250.0 turnL 3".

import (
	"fmt"
	"io"
	"os"
	"strings"
)

type watch struct {
	name string
	ids  []int32
	prev int64 // total spikes at last report
}

func (b *Brain) total(w *watch) int64 {
	var n int64
	for _, i := range w.ids {
		n += int64(b.count[i])
	}
	return n
}

// watchCmd handles "watch", "watch <name> <regex>" and "unwatch <name>".
func (b *Brain) watchCmd(f []string) {
	if f[0] == "unwatch" {
		if len(f) < 2 {
			return
		}
		ws := b.watches[:0]
		for _, w := range b.watches {
			if w.name != f[1] {
				ws = append(ws, w)
			}
		}
		b.watches = ws
		return
	}
	if len(f) < 3 {
		for _, w := range b.watches {
			fmt.Fprintf(os.Stderr, "# watch %s (%d neurons)\n", w.name, len(w.ids))
		}
		return
	}
	ns, err := b.match(strings.Join(f[2:], " "))
	if err != nil {
		fmt.Fprintln(os.Stderr, "#", err)
		return
	}
	w := &watch{name: f[1], ids: ns}
	w.prev = b.total(w)
	b.watchCmd([]string{"unwatch", f[1]}) // replace an existing group of that name
	b.watches = append(b.watches, w)
	fmt.Fprintf(os.Stderr, "# watch %s -> %d neurons\n", w.name, len(ns))
}

// report prints and restarts every group's window count.
func (b *Brain) report(out io.Writer) {
	t := float64(b.step) * dt
	for _, w := range b.watches {
		n := b.total(w)
		if n < w.prev { // counters were reset
			w.prev = 0
		}
		fmt.Fprintf(out, "W %.1f %s %d\n", t, w.name, n-w.prev)
		w.prev = n
	}
}
