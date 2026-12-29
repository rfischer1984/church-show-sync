#!/bin/bash
# Builds the version before this one from its own source, to try an update from it.
# Usage: tools/build-before.sh <image name>. Needs the project's full history.
set -euo pipefail
# 0.24.0a. Move this on with each version.
before=b108626f22c3dd4163f71a03a4c5108f13a4718b
git archive "$before" | docker build -t "$1" -
