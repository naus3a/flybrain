package main

// Parallel stepping.
//
// Neurons are split into J contiguous index ranges, one per worker. A worker
// only ever writes to the neurons in its own range, so there are no locks and
// no races: the one shared write target, g[], is partitioned with the neurons.
//
// To make that work for spike delivery, each source neuron's outgoing edges are
// grouped by the worker that owns the target, so worker j can walk exactly the
// edges it is allowed to write. sub[p*(J+1)+j] .. sub[p*(J+1)+j+1] is that slice
// of p's edges; sub[p*(J+1)] == rowPtr[p] and sub[p*(J+1)+J] == rowPtr[p+1].
//
// Spikes are collected per worker and merged in index order afterwards, so
// dopamine and printing stay serial and deterministic. Only the Poisson draws
// differ between -j settings, because each worker draws from its own stream.

import (
	"math/rand"
	"time"
)

func (b *Brain) owner(i int32) int {
	j := int(i / b.chunk)
	if j >= b.J {
		j = b.J - 1
	}
	return j
}

// partition groups every neuron's outgoing edges by target worker and starts
// the worker goroutines.
func (b *Brain) partition(j int) {
	N := int32(len(b.ids))
	if j < 1 {
		j = 1
	}
	if int32(j) > N {
		j = int(N)
	}
	if j > 63 { // cnt below is a fixed-size scratch array
		j = 63
	}
	b.J = j
	b.chunk = (N + int32(j) - 1) / int32(j)

	J := b.J
	b.sub = make([]int32, (int(N)+1)*(J+1))
	col := make([]int32, len(b.col))
	w := make([]float32, len(b.w))
	var cnt [64]int32 // edges per worker, for one source neuron
	for p := int32(0); p < N; p++ {
		lo, hi := b.rowPtr[p], b.rowPtr[p+1]
		for x := 0; x <= J; x++ {
			cnt[x] = 0
		}
		for k := lo; k < hi; k++ {
			cnt[b.owner(b.col[k])]++
		}
		base := int(p) * (J + 1)
		off := lo
		for x := 0; x < J; x++ { // sub-block starts
			b.sub[base+x] = off
			off += cnt[x]
			cnt[x] = b.sub[base+x] // reuse as the fill cursor
		}
		b.sub[base+J] = hi
		for k := lo; k < hi; k++ {
			x := b.owner(b.col[k])
			col[cnt[x]], w[cnt[x]] = b.col[k], b.w[k]
			cnt[x]++
		}
	}
	b.sub[int(N)*(J+1)+J] = b.rowPtr[N]
	b.col, b.w = col, w

	b.wactive = make([][]int32, J)
	b.wspike = make([][]int32, J)
	b.wrng = make([]*rand.Rand, J)
	for x := 0; x < J; x++ {
		b.wrng[x] = rand.New(rand.NewSource(time.Now().UnixNano() + int64(x)*7919))
	}
	if J == 1 {
		return
	}
	b.sig = make([]chan int, J)
	for x := 0; x < J; x++ {
		b.sig[x] = make(chan int)
		go func(x int) {
			for ph := range b.sig[x] {
				if ph == 0 {
					b.deliver(x)
				} else {
					b.update(x)
				}
				b.wg.Done()
			}
		}(x)
	}
}

func (b *Brain) wake(i int32) {
	if !b.isActive[i] {
		b.isActive[i] = true
		j := b.owner(i)
		b.wactive[j] = append(b.wactive[j], i)
	}
}

// deliver applies spikes fired tDly ago to the targets worker j owns.
func (b *Brain) deliver(j int) {
	J := b.J
	for _, p := range b.ring[int(b.step)%len(b.ring)] {
		base := int(p)*(J+1) + j
		for k := b.sub[base]; k < b.sub[base+1]; k++ {
			q := b.col[k]
			if b.step < b.refUntil[q] { // input arriving while refractory is lost
				continue
			}
			b.g[q] += b.w[k]
			b.wake(q)
		}
	}
}

// update integrates worker j's active neurons one step and records their spikes.
func (b *Brain) update(j int) {
	rng, refSteps := b.wrng[j], int32(tRef/dt)
	keep := b.wactive[j][:0]
	for _, i := range b.wactive[j] {
		if b.dead[i] {
			b.v[i], b.g[i], b.isActive[i] = vRest, 0, false
			continue
		}
		refractory := b.step < b.refUntil[i]
		if !refractory {
			u := b.v[i] - vRest
			b.v[i] = vRest + u*decV + b.g[i]*gToV
			b.g[i] *= decG
		}
		stim := b.rate[i] > 0
		if stim && rng.Float32() < b.rate[i]*dt/1000 {
			b.v[i] += wSyn * fPoi
		}
		if b.v[i] >= vTh && (!refractory || stim) {
			b.v[i], b.g[i] = vReset, 0
			b.refUntil[i] = b.step + refSteps
			b.count[i]++
			b.lastSpike[i] = b.step
			b.wspike[j] = append(b.wspike[j], i)
		}
		quiet := !stim && b.step >= b.refUntil[i] &&
			abs(b.g[i]) < 1e-3 && abs(b.v[i]-vRest) < 1e-3
		if quiet {
			b.v[i], b.g[i], b.isActive[i] = vRest, 0, false
		} else {
			keep = append(keep, i)
		}
	}
	b.wactive[j] = keep
}

func (b *Brain) run(phase int) {
	if b.J == 1 {
		if phase == 0 {
			b.deliver(0)
		} else {
			b.update(0)
		}
		return
	}
	b.wg.Add(b.J)
	for _, c := range b.sig {
		c <- phase
	}
	b.wg.Wait()
}

// Step advances 0.1 ms; emit is called for each spike.
// Follows Shiu et al. / Brian2: inputs arriving while refractory are lost,
// reset clears v and g, poisson events add straight to v and ignore refractoriness.
func (b *Brain) Step(emit func(i int32)) {
	slot := int(b.step) % len(b.ring)
	b.run(0)
	b.ring[slot] = b.ring[slot][:0] // reused for the spikes fired below
	b.run(1)

	for j, sp := range b.wspike { // serial tail: order is index order, whatever -j is
		for _, i := range sp {
			b.ring[slot] = append(b.ring[slot], i)
			if b.learn != nil && b.learn.isDAN[i] {
				b.learn.dopamine(b, i)
			}
			emit(i)
		}
		b.wspike[j] = sp[:0]
	}

	b.step++
	if b.onWindow != nil && b.window > 0 && b.step%b.window == 0 && len(b.watches) > 0 {
		b.onWindow()
	}
}
