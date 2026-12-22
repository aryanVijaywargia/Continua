#!/bin/sh
[ "$(bin/items data/17.tsv)" = "2" ] || { echo "bin/items: wrong count"; exit 1; }
echo "items ok"
