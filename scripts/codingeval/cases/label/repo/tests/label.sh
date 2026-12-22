#!/bin/sh
[ "$(bin/label 'Sea Rose' 4)" = "SEA-ROSE-B4" ] || { echo "bin/label: wrong label"; exit 1; }
echo "labels ok"
