#!/usr/bin/env sh
set -e
# Source this file for app-level proxy only; it does not change system routes.
export http_proxy=http://127.0.0.1:1080
export https_proxy=http://127.0.0.1:1080
export HTTP_PROXY=$http_proxy
export HTTPS_PROXY=$https_proxy
echo 'Fabric app proxy env active for this shell: 127.0.0.1:1080'
