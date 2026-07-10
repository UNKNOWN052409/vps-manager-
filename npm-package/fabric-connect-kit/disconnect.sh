#!/usr/bin/env bash
# Fabric Connect — Disable proxy
unset HTTP_PROXY HTTPS_PROXY FABRIC_CORE_URL FABRIC_AUTH_TOKEN
echo "✅ Fabric proxy disconnected"
