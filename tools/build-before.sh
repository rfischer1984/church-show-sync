#!/bin/bash
# Builds the version before this one from its own source, to try an update from it.
# Usage: tools/build-before.sh <image name>. Needs the project's full history.
set -euo pipefail
# 0.26.0a. Move this on with each version.
before=1874610606c24f3063f0167aeeb456a1c63ae61a
git archive "$before" | docker build -t "$1" -
