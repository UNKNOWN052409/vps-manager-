#!/bin/bash
set -euo pipefail

# This script runs every time your Studio starts, from your home directory.

# Logs from previous runs can be found in ~/.lightning_studio/logs/

# Auto-start ML engine, tunnel-server, and soak test
python3 /teamspace/studios/this_studio/lightning_startup.py
