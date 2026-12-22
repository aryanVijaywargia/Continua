#!/bin/sh
[ -s data/notices.txt ] || { echo "notices: there are none"; exit 1; }
echo "notices ok"
