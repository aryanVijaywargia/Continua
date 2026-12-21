# The landing page animation

`film.html` is the animation: one shot of 43.2 seconds, 1920 x 1080, that loops. `music.py` makes its
soundtrack from sine waves and noise. It uses no samples and no third-party music, so no licence applies.
Both files use the same grid: 100 beats a minute, 18 bars.

```bash
python3 directions/music.py renders/directions/music.wav
node directions/render.mjs film clip 60
bash directions/join.sh
```

The result is `renders/directions/continua-line.mp4` and its poster. `recorder.html`, `stack.html` and
`line.html` are the three first looks. `render.mjs <name> still <seconds> ...` writes single frames,
`sheet.py` joins them, and `seam.py` checks that a loop closes.
