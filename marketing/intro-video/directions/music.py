"""The soundtrack of film.html. All sound is made here from sine waves and noise: no samples, no
third-party music. 100 beats a minute, 18 bars, the same grid as the picture.

python3 music.py out.wav
"""

import sys

import numpy as np
from scipy.io import wavfile
from scipy.signal import butter, fftconvolve, sosfilt

SR = 48000
BEAT = 0.6
BARS = 18
TOTAL = BARS * 4 * BEAT
SIZE = int(TOTAL * SR)
rng = np.random.default_rng(7)

dry = np.zeros((SIZE + SR * 8, 2))
wet = np.zeros_like(dry)
echo = np.zeros_like(dry)
pads = np.zeros_like(dry)


def freq(note):
    return 440.0 * 2 ** ((note - 69) / 12)


def at(bar, beat=0.0):
    return (bar * 4 + beat) * BEAT


def lowpass(x, cut, order=2):
    return sosfilt(butter(order, cut, "low", fs=SR, output="sos"), x, axis=0)


def highpass(x, cut, order=2):
    return sosfilt(butter(order, cut, "high", fs=SR, output="sos"), x, axis=0)


def place(bus, sound, start, gain, pan=0.0):
    i = int(max(0, start) * SR)
    left, right = np.cos((pan + 1) * np.pi / 4), np.sin((pan + 1) * np.pi / 4)
    n = min(len(sound), len(bus) - i)
    bus[i : i + n, 0] += sound[:n] * gain * left
    bus[i : i + n, 1] += sound[:n] * gain * right


def keys(note, length=1.8, bright=1.0):
    """A soft electric piano: one sine bends the phase of another, and the bend fades first."""
    t = np.arange(int(length * SR)) / SR
    f = freq(note)
    bend = 1.5 * bright * np.exp(-t * 5.5) * np.sin(2 * np.pi * f * t)
    bell = 0.35 * bright * np.exp(-t * 16) * np.sin(2 * np.pi * f * 7 * t)
    body = np.sin(2 * np.pi * f * t + bend + bell) + 0.25 * np.sin(2 * np.pi * f * 1.003 * t)
    return body * np.exp(-t * 2.6) * np.minimum(1, t / 0.004) * np.minimum(1, (length - t) / 0.05)


def wood(note, length=0.9):
    """A mallet on wood."""
    t = np.arange(int(length * SR)) / SR
    f = freq(note)
    tone = np.sin(2 * np.pi * f * t) * np.exp(-t * 7) + 0.3 * np.sin(2 * np.pi * f * 3.93 * t) * np.exp(-t * 26)
    return tone * np.minimum(1, t / 0.002)


def play(kind, note, start, gain, pan=0.0, room=0.35, repeat=0.0):
    start += rng.normal(0, 0.004)
    sound = kind(note) * (1 + rng.normal(0, 0.06))
    place(dry, sound, start, gain, pan)
    place(wet, sound, start, gain * room, pan)
    if repeat:
        place(echo, sound, start, gain * repeat, pan)


def pad(notes, start, length, gain, cut):
    t = np.arange(int((length + 1.2) * SR)) / SR
    shape = np.minimum(1, t / 0.9) * np.minimum(1, np.maximum(0, (length + 1.2 - t) / 1.2))
    for k, note in enumerate(notes):
        for side in (-1, 1):
            f = freq(note) * (1 + side * 0.0022)
            phase = 2 * np.pi * f * t + rng.uniform(0, 6)
            tone = sum(np.sin(phase * h) / h**1.4 for h in range(1, 7) if f * h < 9000)
            tone = lowpass(tone, cut) * shape * (1 + 0.12 * np.sin(2 * np.pi * 0.21 * t + k))
            place(pads, tone, start, gain, side * 0.75)


def bass(note, start, length, gain):
    t = np.arange(int(length * SR)) / SR
    f = freq(note)
    tone = np.tanh(1.3 * np.sin(2 * np.pi * f * t) + 0.25 * np.sin(4 * np.pi * f * t))
    place(dry, tone * np.minimum(1, t / 0.012) * np.exp(-t * 0.9) * np.minimum(1, (length - t) / 0.06), start, gain)


kicks = []


def kick(start, gain):
    t = np.arange(int(0.32 * SR)) / SR
    sweep = 2 * np.pi * np.cumsum(46 + 70 * np.exp(-t * 38)) / SR
    place(dry, np.sin(sweep) * np.exp(-t * 13) * np.minimum(1, t / 0.002), start, gain)
    kicks.append(start)


def noise(length, fade, low, high):
    n = int(length * SR)
    return highpass(lowpass(rng.normal(0, 1, n), high), low) * np.exp(-np.arange(n) / SR * fade)


def shaker(start, gain, pan):
    place(dry, noise(0.07, 60, 6500, 15000), start + rng.normal(0, 0.003), gain, pan)


def snap(start, gain):
    sound = noise(0.22, 26, 900, 5200)
    place(dry, sound, start, gain, 0.08)
    place(wet, sound, start, gain * 0.7, -0.1)


def swell(start, length, gain):
    """Air that rises into the next part."""
    n = int(length * SR)
    k = np.linspace(0, 1, n)
    air = highpass(rng.normal(0, 1, n), 500)
    mixed = lowpass(air, 1200) * (1 - k) + lowpass(air, 6000) * k
    for side in (-0.6, 0.6):
        place(wet, np.roll(mixed, int(side * 900)) * k**2.4, start, gain, side)


# Four chords in D major: root for the bass, then the notes above.
CHORDS = [
    (38, [57, 61, 64, 66]),
    (35, [57, 59, 62, 66]),
    (43, [55, 59, 62, 66]),
    (45, [57, 59, 62, 64]),
]
LADDER = [
    [62, 66, 69, 73, 74, 78],
    [59, 62, 66, 69, 74, 78],
    [59, 62, 67, 69, 74, 78],
    [57, 62, 64, 69, 71, 76],
]


def chord(bar):
    return CHORDS[bar % 4]


# The pad is under everything, darker while the failed step is open.
for bar in range(BARS):
    dark = bar in (4, 5)
    root, notes = CHORDS[0] if bar >= 15 else chord(bar)
    pad(notes, at(bar) - (0.25 if bar else 0), 4 * BEAT, 0.017 if dark or bar == 0 else 0.022, 520 if dark else 950 + 45 * min(bar, 12))

# The motif of the logo: four notes, at the start and again at the end.
MOTIF = [(0, 74), (0.5, 78), (1, 81), (2, 76)]
for beat, note in MOTIF:
    play(keys, note, at(0, beat), 0.15, 0.15, 0.6, 0.35)
    play(keys, note, at(15, beat + 0.5), 0.17, -0.1, 0.6, 0.35)
play(keys, 74, at(16), 0.15, 0, 0.7, 0.3)
play(keys, 62, at(16), 0.13, 0, 0.7)

# The figure that runs: it follows the beads, rests while the step is open, then returns full.
ORDER = [0, 2, 3, 1, 4, 2, 5, 3]
for bar in range(1, 15):
    if bar in (3, 4, 5):
        continue
    ladder = LADDER[bar % 4]
    for k in range(8):
        if bar == 6 and k < 6:
            continue
        loud = (0.085 if bar < 3 else 0.095) * (1.25 if k % 4 == 0 else 1)
        play(keys, ladder[ORDER[k]], at(bar, k / 2), loud, 0.45 * (-1) ** k, 0.3, 0.3)

# The call fails: two low notes that do not fit. Then the retry climbs back.
for note, gain in ((50, 0.13), (51, 0.11)):
    play(wood, note, at(1, 4.2), gain, 0, 0.6)
for k, note in enumerate((66, 69, 73, 78)):
    play(wood, note, at(1, 4.2 + 0.35 * k), 0.10, 0.3 - 0.2 * k, 0.4)

# The six lines fall into six rows.
for k, note in enumerate((86, 83, 81, 78, 76, 74)):
    play(wood, note, at(3) + 0.55 + k * 0.16, 0.13, -0.5 + k * 0.2, 0.5, 0.25)

# The step is open: one note for each row that is written.
play(wood, 57, at(4), 0.14, 0, 0.5)
play(wood, 45, at(4, 1), 0.2, 0, 0.5)
for k, note in enumerate((69, 65, 64, 69)):
    play(keys, note, at(4, 2.4 + k), 0.12, 0.25 * (-1) ** k, 0.7, 0.3)
play(wood, 45, at(6, 1), 0.16, 0, 0.5)

# The search types, then finds.
for k in range(13):
    play(wood, 86 + (k % 3) * 2, at(8) + 0.13 + k / 15, 0.028, 0.2, 0.3)
for k, note in enumerate((74, 78, 81)):
    play(keys, note + 12, at(8, 2 + k * 0.25), 0.07, 0.3, 0.7, 0.4)

# Two runs: a phrase, and the same phrase that ends earlier.
for beat, note in ((0, 81), (0.5, 78), (1, 76), (1.5, 74), (2.5, 69)):
    play(wood, note, at(10, beat), 0.13, -0.4, 0.45, 0.2)
for beat, note in ((0, 81), (0.5, 78), (1, 76), (1.5, 74)):
    play(wood, note, at(11, beat), 0.13, 0.4, 0.45, 0.2)
play(keys, 86, at(11, 2), 0.09, 0, 0.8, 0.4)

# The five lines rise into the tree: the fall of bar 3, upside down.
for k, note in enumerate((74, 76, 78, 81, 86)):
    play(wood, note, at(12, 1) + k * 0.16, 0.13, 0.5 - k * 0.22, 0.5, 0.25)

# The run plays again. Where the call failed before, the phrase now goes on and closes.
for beat, note in ((1.1, 78), (1.85, 81), (2.6, 83), (3.5, 86), (5, 90)):
    play(wood, note, at(13, beat), 0.12, 0.25 * (-1) ** int(beat), 0.5, 0.3)
for note in (74, 78, 81):
    play(keys, note, at(14, 1.2), 0.09, 0, 0.7, 0.3)

# Bass.
for bar in range(1, 15):
    root, _ = chord(bar)
    if bar in (4, 5):
        bass(root, at(bar), 3.6 * BEAT, 0.10)
    elif bar < 4:
        bass(root, at(bar), 1.8 * BEAT, 0.13)
        bass(root, at(bar, 2.5), 1.2 * BEAT, 0.11)
    elif bar > 6:
        for beat, length, step in ((0, 1.3, 0), (1.5, 0.45, 0), (2.5, 0.9, 0), (3.5, 0.45, 7)):
            bass(root + step, at(bar, beat), length * BEAT, 0.15)
bass(38, at(15), 8 * BEAT, 0.12)

# Drums: a pulse for the run, the full beat for the view over all runs.
for bar in (1, 2, 3):
    for beat in range(4):
        kick(at(bar, beat), 0.17)
        if bar > 1:
            shaker(at(bar, beat + 0.5), 0.05, 0.3)
swell(at(5, 3), 4 * BEAT, 0.02)
for bar in range(7, 15):
    for beat in (0, 1, 2, 3):
        kick(at(bar, beat), 0.27 if beat % 2 == 0 else 0.22)
    for beat in (1, 3):
        snap(at(bar, beat), 0.055)
    for k in range(16):
        swing = 0.018 if k % 2 else 0
        shaker(at(bar, k / 4) + swing, (0.065, 0.028, 0.05, 0.028)[k % 4], 0.35)
swell(at(12, 1), 3 * BEAT, 0.013)
kick(at(15), 0.27)

# Echo: a dotted eighth, from side to side.
step = int(0.75 * BEAT * SR)
soft = lowpass(echo, 2600)
for turn in range(1, 5):
    side = soft[:, ::-1] if turn % 2 else soft
    dry[step * turn :] += side[: -step * turn] * 0.5**turn

# The pad makes room for the kick.
duck = np.ones(len(pads))
for start in kicks:
    i, n = int(start * SR), int(0.34 * SR)
    duck[i : i + n] = np.minimum(duck[i : i + n], 0.62 + 0.38 * np.linspace(0, 1, n) ** 1.5)
pads = highpass(pads, 170) * duck[:, None]
wet += pads * 0.5

# Room: noise that dies away, a different one for each ear.
n = int(2.6 * SR)
fall = np.exp(-np.arange(n) / SR * 2.7) * np.minimum(1, np.arange(n) / (0.012 * SR))
room = np.stack([fftconvolve(wet[:, c], lowpass(rng.normal(0, 1, n), 5200) * fall)[: len(wet)] for c in (0, 1)], axis=1)
room = highpass(room, 180) * 0.016

mix = highpass(dry + pads + room, 28)
print("parts, rms:", {k: round(float(np.sqrt(np.mean(v[:SIZE] ** 2))), 4) for k, v in {"dry": dry, "pads": pads, "room": room}.items()})
mix = mix[:SIZE]
mix = np.tanh(mix / np.max(np.abs(mix)) * 1.25) / np.tanh(1.25)
clock = np.arange(SIZE) / SR
mix *= (np.minimum(1, clock / 0.02) * np.clip((TOTAL - clock) / 1.5, 0, 1) ** 1.2)[:, None]
wavfile.write(sys.argv[1], SR, (mix * 0.7 * 32767).astype(np.int16))
