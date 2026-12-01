#!/bin/sh
set -eu

ver=${1:?usage: release-notes.sh VERSION}

awk -v header="## [$ver]" '
  index($0, header) == 1 { capture = 1; next }
  capture && /^## \[/ { exit }
  capture { print }
' CHANGELOG.md
