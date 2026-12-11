#!/bin/bash
set -e

# The Makefile pins the generator versions; keep one generation path.
exec make generate
