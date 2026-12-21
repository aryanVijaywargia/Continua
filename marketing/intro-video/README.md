# Continua introductory video

The source of the 61-second landing page video. [HyperFrames](https://github.com/heygen-com/hyperframes)
renders `index.html` to an MP4, one frame at a time.

The story: a support agent says it refunded a customer once, but it refunded them twice.
Continua shows the second refund, and a session compare shows that the fix works.
Every console picture is a capture of Continua 0.2.0 with the sample agent in `capture/demo/`.

## Files

- `index.html`: the scenes, the on-screen text and the timeline
- `voice.txt`, `assets/voice/`: the narration text and its audio (Kokoro, voice `af_heart`, made locally)
- `captions.vtt`: captions with the narration times
- `capture/`: the sample agents and the script that captures the console
- `assets/app/`: the captured pictures, and `rects.js` with the positions of the highlighted rows

## Render

You need Node 22.19 or newer and FFmpeg.

```bash
npm run check
npm run render
sh web.sh
```

`renders/` (not in git) then has the full render, `continua-intro-web.mp4` for the landing page,
and `continua-intro-poster.jpg`.

## Capture the console again

1. Build a Continua release and start it with an empty `CONTINUA_HOME`.
2. Run `CONTINUA_ENDPOINT=<url> node capture/capture.mjs <continua checkout> <url>`.
3. Change the version in the bottom band of `index.html`.
4. Look at the highlights in the "Two refunds" and "This time, one refund" scenes.
