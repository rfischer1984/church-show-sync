#!/bin/bash
# Builds the version before this one from its own source, to try an update from it.
# Usage: tools/build-before.sh <image name>. Needs the project's full history.
set -euo pipefail
# 0.25.1a. Move this on with each version.
before=d992f660382c320994338fecd6e052252cb444de
git archive "$before" | docker build -t "$1" -
