#!/bin/sh
# Build all Go modules in the monorepo
set -e
for d in nexus client sentry protocol chaos/harness scale_test; do
  (cd "$d" && go build ./...)
done
echo "✅ All modules built"
