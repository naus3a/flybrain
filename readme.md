# flybrain

A simulated fruit fly brain in ~750 lines of Go, standard library only.

It loads the real wiring diagram of an adult female fruit fly (FlyWire, ~138k neurons, ~3.7M connections) and runs every neuron as a simple spiking unit. You poke neurons, watch which others fire, lesion them, and let the fly learn. That's the whole toy.

It reproduces the core result of Shiu et al. 2024 (Nature): tasting sugar drives the feeding motor neurons, bitter doesn't. Verified on this build:

| Experiment | Swallowing motor neuron spikes in 1 s |
|---|---|
| sugar | 1605 |
| bitter | 0 |
| sugar + bitter | 1101 |

---

## 1. Neuroscience in five minutes

You only need these ideas to use this:

- **Neuron**: a cell that collects input and occasionally fires a **spike** (an all-or-nothing electrical pulse). In this model a neuron is just a number, its voltage. It rests at -52 mV. Inputs push it up or down. If it reaches -45 mV it spikes, resets, and is deaf for 2.2 ms.
- **Synapse**: a connection from one neuron to another. The connectome tells us how many synapses link each pair. More synapses = stronger push (0.275 mV each). A spike takes 1.8 ms to arrive.
- **Excitatory vs inhibitory**: every neuron releases a chemical (**neurotransmitter**). Acetylcholine (`ACH`) and most others push the target *toward* firing. `GABA` and glutamate (`GLUT`) push it *away*. This sign is the only thing besides wiring that the model knows.
- **Firing rate (Hz)**: spikes per second. 0 Hz = silent, 100 Hz = busy, ~450 Hz = the physical max here.
- **Afferent / efferent**: afferent = coming *in* (sensory neurons: taste, smell, sight, touch). Efferent = going *out* (motor neurons that move muscles, descending neurons that send commands to the body).
- **Stimulation**: we can't make the fly taste sugar, so we do what lab scientists do with lasers (optogenetics): force the sugar-sensing neurons to fire at a chosen rate. Everything downstream is just the wiring doing its thing.
- **Lesion**: silencing a neuron to see what breaks. If killing X stops behaviour Y, X is on the path to Y.

**Cause and effect in one line:** you `stim` sensory neurons → they spike → spikes travel along synapses → excitatory ones push neighbours toward threshold, inhibitory ones hold them back → some neighbours fire → repeat → eventually motor neurons fire. That chain is the fly's "decision".

The model brain is silent at rest: nothing happens until you stimulate something.

---

## 2. Setup

### Get the data

At https://codex.flywire.ai, sign in and open **Download Data** for FlyWire / FAFB. Download these four and put them **in the same folder as the `flybrain` executable**:

| File | What it is |
|---|---|
| `connections_princeton.csv.gz` | The wiring: who connects to whom, how many synapses, which neurotransmitter |
| `classification.csv.gz` | Each neuron's broad category, side of the brain, nerve |
| `consolidated_cell_types.csv.gz` | Each neuron's specific type name |
| `names.csv.gz` | Each neuron's name / brain-region label |

Leave them gzipped. On macOS use `gzcat` (not `zcat`) to peek inside.

### Build and sanity-check

    go build
    ./flybrain -learn -t 200 -q -top 0

Expected:

    # 138533 neurons, 3754052 edges, 8 threads, loaded in ~4s
    # learning: 5177 KC, 96 MBON, 313 DAN (263 mapped to compartments), 21275 plastic synapses

Use `go build`, not `go run`: the program looks for the data next to the executable, and `go run` puts the executable in a temp folder.

Runs anywhere Go runs: Linux, macOS, a Raspberry Pi, Termux on Android (`pkg install golang`). Memory ~150 MB.

---

## 3. Three ways to run it

### Batch: stimulate, run, report

    ./flybrain -stim 'sugar/water=100' -t 1000 -q

Runs 1000 ms, then prints the 20 most active neurons (stderr).

### Script: a repeatable experiment

    printf 'stim sugar/water 100\nwait 1000\ncount ingestion_motor\n' | ./flybrain -script - -q -top 0

Commands are read in order; `wait <ms>` advances time as fast as the CPU allows. Use a file instead of `-` for longer protocols (see `protocol_example.txt`). Same inputs → nearly the same numbers (stimulation is random, so expect small run-to-run variation).

### Live: a fly that runs in real time

    ./flybrain -live -q -learn -memory fly.mem

Type commands while it runs. Ctrl-C quits (and saves memories if `-memory` is set). If heavy stimulation makes it slower than real time, the fly simply thinks in slow motion.

---

## 4. Speed

Only neurons that are currently doing something get computed, so a quiet brain runs far faster than real time and a brain under heavy sensory drive runs far slower. Expect roughly:

| Situation | Rough speed |
|---|---|
| Nothing stimulated | thousands × real time |
| One sensory class (e.g. sugar) | ~0.3 × real time |
| Continuous input from a world or robot | 0.05 – 0.2 × real time |

So a fly driven by live sensors thinks in slow motion. That is a property of the model, not a bug, and it matters only when something outside is waiting on it.

`-j` splits the work across cores. Neurons are divided into contiguous ranges, one per worker, and each worker only writes to its own range: no locks, no races. Spikes are merged afterwards in index order, so dopamine and printed output stay deterministic regardless of `-j`. Measured 2.03× on 2 cores; expect 5–8× on a laptop, less on cores that are not all equal (an Apple M-series mixes performance and efficiency cores).

Selector lookups are cached, so a world or robot re-sending the same `stim` selectors every tick costs nothing after the first time. Without that cache, scanning 138k labels per command dominated everything else — if you add a command path of your own, keep it out of the per-tick loop or let it go through `match`.

If it is still too slow:

- **Drive fewer neurons.** Sensory gain is the main cost: a world that stimulates 273 ocellar neurons at 120 Hz wakes far more of the brain than one that stimulates 20 at 60 Hz.
- **`-min-syn 10`** roughly halves the edges, at some cost in fidelity.
- **Let whatever is driving the brain move further per unit of brain time** instead of trying to make the brain faster.

The Poisson draws differ between `-j` settings because each worker has its own random stream, so two runs at different `-j` are statistically equivalent, not identical.

---

## 5. Commands (the action verbs)

`upstream` and `downstream` read the wiring only — no simulation runs, so they work before you stimulate anything. Weights are summed and signed: a negative total means that partner inhibits the group.

Every command except `wait`, `reset`, `mem`, `save`, `load`, `watch`, `unwatch` takes a **regex** that selects neurons (see section 6). Usable in live mode and in scripts.

| Command | What it does | Neuroscience meaning |
|---|---|---|
| `stim <regex> <hz>` | Make matching neurons fire randomly at `<hz>` (default 150) | Optogenetic activation: "the fly tastes / sees / feels this" |
| `stim <regex> 0` | Stop stimulating them | Stimulus removed |
| `kill <regex>` | Silence them completely | Lesion |
| `revive <regex>` | Undo `kill` | |
| `count <regex>` | Print total spikes of matching neurons since last `reset` (stdout) | Your measurement |
| `reset` | Zero all spike counters | Start a new measurement window |
| `list <regex>` | Print matching neurons with labels (stderr, can be long) | Look things up |
| `upstream <regex>` | The 25 strongest direct inputs to that group, with sign | Why doesn't X ever fire? |
| `downstream <regex>` | The 25 strongest direct targets of that group | What does X actually reach? |
| `watch <name> <regex>` | Every window (`-window`, default 50 ms) print `W <t_ms> <name> <spikes>` to stdout | Continuous readout, e.g. for driving a body |
| `unwatch <name>` | Stop watching that group. `watch` alone lists groups | |
| `wait <ms>` | Advance time (script mode only) | |
| `mem` | Show the 10 output neurons whose input changed most by learning | What the fly has learned |
| `save <file>` / `load <file>` | Write / read learned memories | Backup / restore a mind |

Lines starting with `#` are ignored (comments in scripts).

⚠ `stim . 0` (stop everything) is safe. `stim . 100` stimulates *every neuron in the brain*: an instant seizure.

---

## 6. Labels: how to name neurons

### How labels are built

Neurons are identified by an 18-digit **root id** (e.g. `720575940618165019`). Nobody remembers those, so at startup flybrain glues every column of the label files into one searchable string per neuron. For example, neuron `720575940618165019` gets this label:

    efferent motor brain_motor_neuron ingestion_motor_neuron putative_primary left PhN CB0700 GNG.780 GNG

Read left to right, the parts are:

- `efferent`: flow. afferent = in, efferent = out, intrinsic = internal
- `motor`: super-class
- `brain_motor_neuron`: class
- `ingestion_motor_neuron`: sub-class
- `putative_primary`: developmental origin (ignore it)
- `left`: side of the brain
- `PhN`: nerve the neuron exits through (pharyngeal nerve)
- `CB0700`: cell type
- `GNG.780`: name (region + number)
- `GNG`: brain region

Not every neuron has every part; missing ones are simply skipped.

A command's regex matches against this string or the root id. So `stim sugar/water 100` hits every neuron whose label contains `sugar/water`; `kill 720575940618165019` hits exactly one.

### Finding the right label

There's no need to memorise anything. Discover:

    printf 'list gustatory\n' | ./flybrain -script - -q -top 0 2>&1 | less

or grep the raw files: `gzcat names.csv.gz | grep -i mbon | head`.

Regex tips: `(?i)` makes it case-insensitive, `.*` means "anything", `|` means "or".

**`&` means "and"**: `DNa02&left` selects neurons whose label matches `DNa02` *and* `left`, in any order. Use it for sides: in labels the side comes *before* the cell type, so `DNa02.*left` matches nothing, while `DNa02&left` works.

### Label cheat-sheet

Seen in this dataset, verified by actually matching neurons:

**Flow & broad categories**

| Label | Meaning |
|---|---|
| `afferent`, `sensory` | Input neurons from sense organs |
| `efferent`, `motor` | Output neurons that drive muscles |
| `descending` | Brain → body command neurons (walk, stop, turn…). Names start with `DN` |
| `ascending` | Body → brain report neurons. Names start with `AN` |
| `intrinsic`, `central` | Internal brain neurons |
| `left`, `right` | Brain hemisphere |

**Taste** (`gustatory`, nerves `MxLbN` = mouthparts, `PhN`/`aPhN` = throat)

| Label | Tastes |
|---|---|
| `sugar/water` | Sweet (type `LB3`). The classic feeding trigger |
| `bitter` | Bitter (types `LB1b/c/e`). Should suppress feeding |
| `low-salt` | Pleasant salt |
| `taste_peg` | Taste pegs inside the mouth |

**Motor neurons** (sub-class names; these move the head and mouth directly)

| Label | Count | Moves |
|---|---|---|
| `ingestion_motor_neuron` | 28 | Swallowing / pumping. Our feeding readout |
| `proboscis_motor_neuron` | 24 | Proboscis extension. The famous MN9 is one of these (not labelled "MN9" here) |
| `neck_motor_neuron` | 26 | Head turning: a nice readout for "where is the fly looking" |
| `antennal_motor_neuron` | 10 | Antenna movement |
| `eye_motor_neuron` | 4 | Retina movement (yes, flies can shift their retina) |
| `crop_motor_neuron`, `salivary_motor_neuron`, `haustellum_motor_neuron` | few | Gut, saliva, mouthparts |

**Brain regions** (last part of the label)

| Label | Region | Role |
|---|---|---|
| `GNG` | Gnathal ganglia | Taste and feeding centre |
| `PRW` | Prow | Taste-related region |
| `AL` | Antennal lobe | Smell (first stop). `ALLN` = its local neurons |
| `MB` | Mushroom body | Learning and memory |
| `ME`, `LO`, `LOP` | Medulla, lobula, lobula plate | Optic lobe layers (vision processing) |
| `SMP`, `CRE`, `LAL` | Various central regions | Integration, navigation, steering |

**Learning circuit** (mushroom body, see section 6)

| Label | Count | Meaning |
|---|---|---|
| `KC` (`KCg-m`, `KCab`, `KCapbp…`) | 5177 | Kenyon cells: encode "which smell/context is this". `KCg-d` and `KCab-p` also get visual input |
| `MBON` | 96 | Mushroom body output neurons: "approach" or "avoid" votes |
| `PAM` (`PAM01`…) | 307 | Dopamine neurons signalling reward |
| `PPL1` (`PPL101`…`PPL108`) | 16 | Dopamine neurons signalling punishment |

**Vision**

| Label | Count | Meaning |
|---|---|---|
| `photo_receptor` | 11153 | All compound-eye photoreceptors |
| `\bR7`, `\bR8` | ~1350 each | Colour/UV photoreceptors, one per eye column. Plain `R7` also matches 4 unrelated `ExR7` cells, hence the `\b` |
| `R1-6` | 8456 | Motion/brightness photoreceptors. They synapse in the lamina, which is only partly reconstructed, so check they drive anything before relying on them |
| `ocellar` | 273 | The three simple eyes on top of the head (`left`, `right`, `center`): light-level sensors, a natural match for a single light sensor |
| `optic` | 77873 | Neurons inside the optic lobes (more than half the brain) |
| `visual_projection` | 7684 | Carry processed vision into the central brain |
| `LPLC2` | 210 | Looming detectors: "something is about to hit me" |
| `\bLC4\b` | 104 | Also looming-sensitive, feeds escape and steering |
| `\bHS[ENS]\b` | 6 | Horizontal-motion cells: "the world rotates left/right" (types HSE, HSS, HSN) |
| `\bVS[0-9m]` | ~20 | Vertical-motion cells (VS1–VS8, VSm) |

Labels include `left`/`right`, so `stim \bR7&left 100` = "light on the left eye".

**Smell, hearing, touch, temperature** (for alternative sensors)

| Label | Count | Meaning |
|---|---|---|
| `ORN_<glomerulus>`, e.g. `ORN_DA1`, `ORN_VA1d` | 2281 total, 54 types | Olfactory receptor neurons, one type per smell channel. `ORN_DA1` detects a fly pheromone (cVA) |
| `JO-A`, `JO-B` | ~400 | Johnston's organ, auditory: antenna vibration = sound |
| `JO-C…`, `JO-D…`, `JO-E…` | ~490 | Johnston's organ, wind and gravity. Good for an accelerometer or fan |
| `eye_bristle`, `head_bristle` | ~1400 | Touch hairs |
| `thermosensory` (`cold`, `heating`) | 29 | Temperature |
| `hygrosensory` (`dry`, `moist`) | 74 | Humidity |

**Movement** (descending neurons: the brain's commands to the body, 1305 in total)

| Label | Count | Known role |
|---|---|---|
| `DNp01` | 2 | The **giant fiber**: escape jump. Driven by looming detectors |
| `DNp02`, `DNp04` | 2 each | Other looming-driven descending neurons (takeoff / avoidance) |
| `DNa02` | 2 | Steering: left vs right activity = turn direction |
| `\bDNa01\b` | 2 | Steering. Without the `\b` it also matches 2 `DNae001` cells |
| `MDN` | 4 | "Moonwalker": walk backwards |
| `DNb…`, `DNg…`, `DNge…`, `DNp…` | many | Other families, named by brain region. Several `DNge` fired during feeding |

There is no forward-walking `P9` label in this dataset, and the brain alone holds no clean "walk forward" switch. Use "not backwards, not escaping" plus steering as the forward signal.

Discovery one-liner, tallying what a word matches (flow, super-class, class):

    printf 'list (?i)visual|optic|photo\n' | ./flybrain -script - -q -top 0 2>&1 | awk '{print $3,$4,$5}' | sort | uniq -c | sort -rn | head -30

Swap the regex for `descending` to explore movement neurons.

Names like `CB0248` are just catalogue numbers for neuron types without a fancy name yet.

---

## 7. Learning

Without `-learn` the wiring is frozen. With it, the mushroom body can form memories, using the rule biologists have found in real flies:

1. A smell (or any context) activates a sparse set of **Kenyon cells**.
2. Kenyon cells excite **MBONs**, which bias behaviour (approach / avoid).
3. If a **dopamine neuron** fires (reward or punishment) within ~300 ms of a Kenyon cell firing, the synapse from that Kenyon cell to the MBONs in that dopamine neuron's area **weakens**.
4. Result: that specific smell no longer drives that MBON. The fly has learned "this smell predicts punishment" (or reward), without affecting other smells.
5. Dopamine *without* recent Kenyon activity slowly **restores** weakened synapses: forgetting / extinction.

Each dopamine neuron's "area" (compartment) is taken from the connectome: the MBONs it actually contacts.

| Flag | Default | Meaning |
|---|---|---|
| `-learn` | off | Turn plasticity on |
| `-lr` | 0.03 | How much one paired dopamine spike weakens a synapse |
| `-rec` | 0.005 | How much one unpaired dopamine spike restores |
| `-tau-e` | 300 | How long (ms) a Kenyon cell stays "eligible" after firing |
| `-kc`, `-mbon`, `-dan` | `\bKC\|Kenyon`, `\bMBON`, `\b(PAM\|PPL1)` | Regexes that find the three cell groups |
| `-memory <file>` | | Load memories at start if present, save on exit |

The memory file lists only changed synapses (`pre,post,ratio`), so the same memories can be loaded into a freshly booted brain.

Typical protocol: probe a smell → pair it with `stim PPL1 50` → wait a few seconds → probe again → compare `count MBON` before vs after. `protocol_example.txt` does exactly this. Leave a few seconds between trials: a stimulus that fired just before training gets partly learned too (trace conditioning, a real effect).

---

## 8. Closing the loop: senses → movement → feedback

The setup this is built for:

1. **Senses in:** a sensor value becomes a stimulation rate on a group of sensory neurons. Left light sensor → `stim ocellar&left <hz>`, right → `stim ocellar&right <hz>` (or `\bR7&left` for the compound eye). An approaching object → `stim LPLC2 <hz>`.
2. **Movement out:** every few tens of ms, `count` the descending neurons, then `reset`. Left vs right `DNa02` → steering. `MDN` → backward, left vs right `neck_motor_neuron` → where the head turns. `DNp01` → jump (or "flee").
3. **Feedback:** reward or punish with dopamine directly (`stim PAM 50` / `stim PPL1 50`), or more naturally through taste (`stim sugar/water`, `stim bitter`) and let the fly's own wiring decide what that means.

### A body in one pipe

`watch` turns the brain into a motor-signal stream. This turns it into wheel speeds for a two-wheeled body (car, Sphero, p5.js sprite):

    ./flybrain -live -q -window 50 \
      -watch turnL='DNa02&left' -watch turnR='DNa02&right' \
      -watch back=MDN -watch flee=DNp01 \
      -watch eat='ingestion_motor|proboscis_motor' |
    awk '$1=="W" { c[$3]=$4 }
         $3=="eat" {                       # last group of the window: decide
           v = 1                            # default: walk forward
           if (c["eat"]  > 0) v = 0         # feeding: stop
           if (c["back"] > 0) v = -1        # moonwalk
           if (c["flee"] > 0) v = 3         # escape burst
           t = 0.3 * (c["turnL"] - c["turnR"])
           print v - t, v + t; fflush()     # left wheel, right wheel
         }'

Groups are reported in the order they were added, so the last one marks the end of a window. Turning sign (does left DNa02 mean turn left?) still needs the calibration run from the HS experiment: flip `t` if it's backwards.

What to expect:

- **Senses → movement is hard-wired** and works from the start. These are reflexes: looming → escape, motion → steering. That's the part to test first.
- **Learning only happens in the mushroom body** (section 7). It changes how strongly a *context* (the Kenyon cell pattern) drives the MBONs, which then nudge behaviour. Most Kenyon cells encode smell; only a minority get visual input. So visual learning will be subtle, and smell (`stim ORN_DA1 100` and friends) is the cleaner learnable cue. Vision for steering, smell as the thing to learn about: that's how real fly experiments are designed too.
- **Taste as feedback: half works.** Tested: `stim bitter 100` drives punishment dopamine (PPL1: 103 spikes in 1 s), so bitter is a natural "ouch". `stim sugar/water` drives *no* reward dopamine (PAM: 0, even at 200 Hz), probably because real sugar reward comes largely from gut/nutrient sensing the model doesn't have. So reward = `stim PAM 50` directly, the way labs do it with optogenetics. Stimulating a single PAM type (e.g. `PAM08`) rewards in fewer compartments: more targeted, weaker effect.

---

## 9. All flags

| Flag | Default | Meaning |
|---|---|---|
| `-conn` | `connections_princeton.csv.gz` next to the executable | Wiring file |
| `-labels` | the three label files next to the executable | Label file; repeatable. Giving any replaces all defaults |
| `-stim 'regex=hz'` | | Stimulate at start; repeatable |
| `-kill regex` | | Lesion at start; repeatable |
| `-t` | 1000 | Batch run length, ms |
| `-script file` | | Run commands from file (`-` = stdin) |
| `-live` | off | Real-time mode, commands from stdin |
| `-q` | off | Don't print spikes |
| `-watch name=regex` | | Watch a group from the start; repeatable |
| `-window` | 50 | Watch reporting window, ms |
| `-top` | 20 | Show N most active neurons at the end (0 = none) |
| `-min-syn` | 5 | Ignore connections weaker than this |
| `-j` | one per CPU core | Worker threads (see Speed below) |
| learning flags | | see section 6 |

**Output:** spikes go to stdout as `<time_ms> <root_id> <label>`, one per line. Everything else (status, `list`, top neurons) goes to stderr with a `#` prefix, except `count` and the `W` watch lines, which go to stdout so you can pipe them.

---

## 10. Bolt-ons (it's just Unix pipes)

- **Media art:** `./flybrain -live | websocat -s 8080` → every spike is an event in a browser / p5.js sketch.
- **Plotter art:** join spikes with *Marked Neuron Coordinates* from Codex (3D position per neuron) to draw the fly's thoughts at their true anatomical positions.
- **Sensors in:** `sensor_reader | awk '{print "stim sugar/water", $1}' | ./flybrain -live -q`.
- **Actuators out:** `./flybrain -live | grep --line-buffered ingestion_motor > /dev/ttyUSB0`.
- **Phone as body (Termux):** `termux-sensor` in, `termux-vibrate` / `termux-torch` out.

---

## 11. What this is not

- **Not a fly upload.** Neurons are single points with fixed rules. No dendrites, no gap junctions, no hormones/neuromodulators except the learning dopamine, no body.
- **Signs are predictions.** The excitatory/inhibitory label comes from machine-learning predictions of neurotransmitter, and some are wrong.
- **Brain only.** No nerve cord (the fly's spinal cord), so no leg or wing motor neurons. For those, the BANC or MANC datasets would need loading.
- **Synapse count ≠ exact strength.** A useful approximation, not ground truth.

It's a faithful re-implementation of a published model that correctly predicts several real fly behaviours. Treat results as hypotheses, not facts about flies.

---

## Model details (for the curious)

Leaky integrate-and-fire, parameters from Shiu et al. 2024:

    20 ms · dv/dt = -52 mV - v + g        (membrane)
     5 ms · dg/dt = -g                    (synaptic input decays)
    spike when v ≥ -45 mV → v = -52 mV, g = 0, refractory 2.2 ms (inputs arriving then are lost)
    each presynaptic spike adds ±0.275 mV × synapse_count to g, 1.8 ms later
    each stimulation event adds 68.75 mV straight to v (≈ instant spike)

Integrated exactly in 0.1 ms steps. Only neurons that are currently doing something get computed, which is why a quiet brain runs far faster than real time.
