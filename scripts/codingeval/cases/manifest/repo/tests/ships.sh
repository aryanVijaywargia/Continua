#!/bin/sh
[ "$(awk -F'\t' 'NF != 3' data/ships.tsv | wc -l | tr -d ' ')" = 0 ] || { echo "ships.tsv: a line is wrong"; exit 1; }
echo "ships ok"
