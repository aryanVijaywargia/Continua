#!/bin/sh
[ "$(bin/sum-hours data/mon.txt)" = "15:45" ] || { echo "sum-hours: wrong sum"; exit 1; }
echo "hours ok"
