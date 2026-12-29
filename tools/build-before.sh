#!/bin/bash
# Builds the version before this one from its own source, to try an update from it.
# Usage: tools/build-before.sh <image name>. Needs the project's full history.
set -euo pipefail
# 0.25.0a. Move this on with each version.
before=2e6b3184a2b3e6dd569ce53fa87b12cf015e8678
git archive "$before" | docker build -t "$1" -
