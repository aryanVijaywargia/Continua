#!/bin/sh
[ "$(bin/parts | head -1)" = "anchor" ] || { echo "bin/parts: wrong list"; exit 1; }
echo "parts ok"
