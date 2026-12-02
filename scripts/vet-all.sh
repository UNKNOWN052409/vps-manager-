#!/bin/sh
# Vet all Go modules in the monorepo
set -e
for d in nexus client sentry protocol chaos/harness scale_test; do
  (cd "$d" && go vet ./...)
done
echo "✅ All modules vetted"
