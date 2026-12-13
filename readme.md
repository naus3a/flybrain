# flybrain

A whole-brain fruit fly in about 350 lines of Go, using only the standard library.

It is a leaky integrate-and-fire model that uses the parameters from Shiu et al. 2024 (Nature). The wiring and the excitatory/inhibitory signs come from the FlyWire connectome (v783, ~139k neurons). GABA and glutamate synapses inhibit, and everything else excites.

## Get the data (5 min)

1. Sign in at https://codex.flywire.ai and open **Download Data** (FAFB / FlyWire, v783).
2. Download  `connections_princeton.csv.gz`
3. Download `classification.csv.gz`
4. Download `consolidated_cell_types.csv.gz`
5. Download `names.csv.gz`

## Run

    go build
    # batch: drive neurons, see who lights up
    ./flybrain -conn connections.csv.gz -labels classification.csv.gz -labels consolidated_cell_types.csv.gz \
               -stim 'sugar=150' -t 1000 -q

    # live: real-time, spikes on stdout, commands on stdin
    ./flybrain -conn ... -labels ... -live

Every non-id column in the label files is merged into one searchable string, so each `-stim`, `-kill` and stdin command takes a regex matched against the root id or the label. To find your targets, `zgrep -i sugar` or `zgrep -i MN9` the label files, or use `list <regex>` in live mode.

Stdin commands in `-live` mode:

    stim <regex> <hz>     poisson drive (0 = off)
    kill <regex>          silence (a lesion)
    revive <regex>
    list <regex>

Stdout prints one line per spike: `<t_ms> <root_id> <label…>`.

## Bolt-ons (pipes, no frameworks)

- **Media art**: `./flybrain -live ... | websocat -s 8080` lets a p5.js sketch on `ws://localhost:8080` use each spike as an event, like a particle, a note or a plotter dot.
- **Sensors in**: `mic_level | awk '{print "stim gustatory", $1*300}' | ./flybrain -live ...`. Map any sensor onto a sensory class such as gustatory, mechanosensory, visual or olfactory.
- **Actuators out**: `./flybrain -live ... | grep --line-buffered 'MN9\|DNa02\|MDN' > /dev/ttyUSB0` sends motor and descending neurons to an Arduino.
  Classics: MN9 drives the proboscis (feeding), DNa01/02 steer, MDN walks backward and P9 walks forward.
- **Cyberpunk mode**: `kill`, `revive` and `stim` are your lesion, wake-up and "jack in" verbs.

## Honest limits

This is a point-neuron model with fixed weights and no plasticity, neuromodulation or body. Signs come from predicted transmitters. The brain-only connectome has no ventral nerve cord (the "spine"), so motor output is approximate. Treat it as a probe of how activity spreads, not an upload.

## Learning (mushroom body)

    ./flybrain -conn ... -labels ... -learn -memory fly.mem -script protocol_example.txt -q

`-learn` makes the synapses from Kenyon cells (KC) to mushroom body output neurons (MBON) plastic:

- **Paired dopamine depresses.** When a dopamine neuron (DAN: PAM = reward, PPL1 = punishment) spikes, it weakens the KC→MBON synapses in its compartment whose KC fired within about 300 ms (`-tau-e`). Strength: `-lr`.
- **Unpaired dopamine restores.** A DAN spike with no recent KC activity pulls weights back toward their naive value (`-rec`). This is extinction, so memories are reversible.
- **A DAN's compartment** is the set of MBONs it contacts in the connectome.

If your label files name the neurons differently, change the selection regexes with `-kc`, `-mbon` and `-dan`. Startup prints how many neurons and synapses each one matched, so check those numbers.

`-memory fly.mem` loads memories at startup if the file exists. It saves them on exit, and on Ctrl-C in live mode. The file lists only the changed synapses (`pre,post,ratio`), so the same weights can be loaded into a fresh brain.

Extra commands, usable in live mode and in scripts:

    mem            the 10 MBONs whose KC input changed most (% of naive)
    save <file>    write memories now
    load <file>    load memories now
    reset          zero the spike counters
    count <regex>  spikes of matching neurons since reset (printed to stdout)
    wait <ms>      script mode only: advance time as fast as possible

`-script file` (or `-script -` to read from stdin) runs an experiment protocol deterministically and much faster than real time.