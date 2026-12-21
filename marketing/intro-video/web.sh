#!/bin/sh
# Makes the web files from the render: a smaller MP4 at -16 LUFS that starts
# before it is fully loaded, and a poster picture.
set -eu
cd "$(dirname "$0")/renders"

target="loudnorm=I=-16:TP=-1.5:LRA=11"
stats=$(ffmpeg -hide_banner -nostats -i continua-intro.mp4 -vn -af "$target:print_format=json" -f null - 2>&1)
value() { printf '%s\n' "$stats" | sed -n "s/.*\"$1\" : \"\(.*\)\".*/\1/p"; }
measured="measured_I=$(value input_i):measured_TP=$(value input_tp):measured_LRA=$(value input_lra):measured_thresh=$(value input_thresh):offset=$(value target_offset)"

ffmpeg -y -hide_banner -loglevel error -i continua-intro.mp4 \
  -c:v libx264 -preset slow -crf 21 -pix_fmt yuv420p \
  -color_range tv -colorspace bt709 -color_primaries bt709 -color_trc bt709 \
  -af "$target:$measured" -c:a aac -b:a 128k -ar 48000 \
  -movflags +faststart continua-intro-web.mp4
ffmpeg -y -hide_banner -loglevel error -ss 9.5 -i continua-intro.mp4 -frames:v 1 \
  -vf scale=in_color_matrix=bt709,format=rgb24 -q:v 2 continua-intro-poster.jpg
