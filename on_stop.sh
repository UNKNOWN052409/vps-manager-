#!/bin/bash
set -euo pipefail

# This script runs every time your Studio sleeps, from your home directory.
# Log all running services before sleep.
ps aux | grep -E "python3|ts2|soak" | grep -v grep | awk '{print $11, $12}' > /tmp/services_before_sleep.txt
echo "Services logged before sleep"
