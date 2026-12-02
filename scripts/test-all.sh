#!/bin/sh
# Test all Go modules in the monorepo
set -e
for d in nexus client sentry protocol chaos/harness scale_test; do
  (cd "$d" && go test ./... -count=1)
done
echo "✅ All modules tested"
