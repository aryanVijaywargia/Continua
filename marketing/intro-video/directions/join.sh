#!/usr/bin/env bash
# Joins the picture and the soundtrack, at -16 LUFS, and writes the poster.
set -euo pipefail
cd "$(dirname "$0")/../renders/directions"
loud=$(ffmpeg -hide_banner -i music.wav -af ebur128 -f null - 2>&1 | awk '/I:/ { value = $2 } END { print value }')
gain=$(awk -v loud="$loud" 'BEGIN { print -16 - loud }')
ffmpeg -y -loglevel error -i film.mp4 -i music.wav -map 0:v -map 1:a -c:v copy -af "volume=${gain}dB" -c:a aac -b:a 192k -movflags +faststart continua-line.mp4
ffmpeg -y -loglevel error -ss 6.9 -i film.mp4 -vf "scale=in_color_matrix=bt709,format=rgb24" -frames:v 1 -q:v 3 continua-line-poster.jpg
