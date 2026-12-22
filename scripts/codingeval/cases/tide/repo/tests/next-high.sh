#!/bin/sh
[ "$(bin/next-high leith 08:00)" = "09:05" ] || { echo "next-high: wrong tide"; exit 1; }
echo "tides ok"
