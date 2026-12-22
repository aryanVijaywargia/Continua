#!/bin/sh
[ "$(cut -f1 data/keys.tsv | sort | uniq -d)" = "" ] || { echo "keys: a key is there twice"; exit 1; }
echo "keys ok"
