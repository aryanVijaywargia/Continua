#!/bin/sh
[ "$(bin/fuel-of heron)" = 225 ] || { echo "fuel-of: wrong sum"; exit 1; }
echo "fuel ok"
