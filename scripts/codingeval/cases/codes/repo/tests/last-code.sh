#!/bin/sh
[ "$(bin/last-code)" = "$(tail -1 data/codes.txt)" ] || { echo "bin/last-code: wrong code"; exit 1; }
echo "codes ok"
