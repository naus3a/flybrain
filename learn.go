package main

// Mushroom-body plasticity: dopamine-gated depression of KC -> MBON synapses.
//
// Biology (Hige et al. 2015, Cohn et al. 2015, Berry et al. 2018), simplified:
//   - Kenyon cells (KCs) sparsely encode odours / sensory context.
//   - Mushroom body output neurons (MBONs) read KCs out and bias behaviour.
//   - Dopamine neurons (DANs: PAM = reward, PPL1 = punishment) each cover a
//     compartment. A DAN spike depresses KC->MBON synapses in its compartment
//     whose KC fired recently (eligibility trace). Dopamine without recent KC
//     activity slowly restores them, so memories are reversible.
//
// Compartment = the MBONs a DAN synapses onto in the connectome.

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
)

type Plastic struct {
	edge  []int32   // index into Brain.col / Brain.w
	pre   []int32   // KC of that edge
	post  []int32   // MBON of that edge
	w0    []float32 // naive weight
	byDAN map[int32][]int32
	isDAN []bool

	lr, rec, tauE float32 // depression per paired DA spike, recovery per unpaired DA spike, trace ms
}

func (b *Brain) setupLearning(kcRe, mbonRe, danRe string, lr, rec, tauE float64) error {
	sel := func(re string) ([]bool, int, error) {
		ns, err := b.match(re)
		m := make([]bool, len(b.ids))
		for _, i := range ns {
			m[i] = true
		}
		return m, len(ns), err
	}
	isKC, nKC, err := sel(kcRe)
	if err != nil {
		return err
	}
	isMB, nMB, err := sel(mbonRe)
	if err != nil {
		return err
	}
	isDA, nDA, err := sel(danRe)
	if err != nil {
		return err
	}

	p := &Plastic{byDAN: map[int32][]int32{}, isDAN: isDA,
		lr: float32(lr), rec: float32(rec), tauE: float32(tauE)}
	toMB := map[int32][]int32{} // MBON -> plastic indices
	for pre := range b.ids {
		if !isKC[pre] {
			continue
		}
		for k := b.rowPtr[pre]; k < b.rowPtr[pre+1]; k++ {
			if q := b.col[k]; isMB[q] && b.w[k] > 0 {
				toMB[q] = append(toMB[q], int32(len(p.edge)))
				p.edge = append(p.edge, k)
				p.pre = append(p.pre, int32(pre))
				p.post = append(p.post, q)
				p.w0 = append(p.w0, b.w[k])
			}
		}
	}
	mapped := 0
	for d := range b.ids {
		if !isDA[d] {
			continue
		}
		seen := map[int32]bool{}
		for k := b.rowPtr[d]; k < b.rowPtr[d+1]; k++ {
			if q := b.col[k]; !seen[q] && toMB[q] != nil {
				seen[q] = true
				p.byDAN[int32(d)] = append(p.byDAN[int32(d)], toMB[q]...)
			}
		}
		if len(seen) > 0 {
			mapped++
		}
	}
	fmt.Fprintf(os.Stderr, "# learning: %d KC, %d MBON, %d DAN (%d mapped to compartments), %d plastic synapses\n",
		nKC, nMB, nDA, mapped, len(p.edge))
	if len(p.edge) == 0 {
		return fmt.Errorf("no KC->MBON synapses found; check -kc/-mbon regexes against your labels")
	}
	if mapped == 0 {
		return fmt.Errorf("no DAN->MBON contacts found; check -dan regex")
	}
	b.learn = p
	return nil
}

// dopamine is called when DAN d spikes.
func (p *Plastic) dopamine(b *Brain, d int32) {
	for _, j := range p.byDAN[d] {
		k := p.edge[j]
		since := float32(b.step-b.lastSpike[p.pre[j]]) * dt
		e := float32(math.Exp(float64(-since / p.tauE))) // 1 = KC just fired, 0 = long ago
		b.w[k] += -p.lr*e*b.w[k] + p.rec*(1-e)*(p.w0[j]-b.w[k])
	}
}

// mem prints the MBONs whose input has changed most (ratio of current/naive KC drive).
func (p *Plastic) mem(b *Brain, n int) {
	sum, sum0 := map[int32]float32{}, map[int32]float32{}
	for j, k := range p.edge {
		sum[p.post[j]] += b.w[k]
		sum0[p.post[j]] += p.w0[j]
	}
	var ms []int32
	for m := range sum {
		ms = append(ms, m)
	}
	sort.Slice(ms, func(x, y int) bool { return sum[ms[x]]/sum0[ms[x]] < sum[ms[y]]/sum0[ms[y]] })
	for _, m := range ms[:min(n, len(ms))] {
		fmt.Fprintf(os.Stderr, "# mem %5.1f%%  %d %s\n", 100*sum[m]/sum0[m], b.ids[m], b.label[m])
	}
}

// save writes "pre post ratio" for every changed plastic synapse.
func (p *Plastic) save(b *Brain, path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	fmt.Fprintln(w, "pre_root_id,post_root_id,ratio")
	for j, k := range p.edge {
		if r := b.w[k] / p.w0[j]; r < 0.9999 || r > 1.0001 {
			fmt.Fprintf(w, "%d,%d,%g\n", b.ids[p.pre[j]], b.ids[p.post[j]], r)
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Close()
}

func (p *Plastic) load(b *Brain, path string) error {
	type pair struct{ a, b int64 }
	ratio := map[pair]float32{}
	err := readCSV(path, func(c func(string) string) error {
		a, _ := strconv.ParseInt(c("pre_root_id"), 10, 64)
		q, _ := strconv.ParseInt(c("post_root_id"), 10, 64)
		r, err := strconv.ParseFloat(strings.TrimSpace(c("ratio")), 32)
		ratio[pair{a, q}] = float32(r)
		return err
	})
	if err != nil {
		return err
	}
	for j, k := range p.edge {
		if r, ok := ratio[pair{b.ids[p.pre[j]], b.ids[p.post[j]]}]; ok {
			b.w[k] = p.w0[j] * r
		}
	}
	fmt.Fprintf(os.Stderr, "# loaded %d memories from %s\n", len(ratio), path)
	return nil
}
