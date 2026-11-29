#!/bin/sh
# start.sh — load local config and start the allday_web server
set -e

repo_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
cd "$repo_dir"

if [ -f "local/env" ]; then
    . ./local/env
fi

export API_BASE_URL
export SECONDARY_BASE_URL
export DATASTORE
export LISTEN_ADDR
export SHOW_BARRIER
export LOG_RESPONSE
export LOG_REQUEST
export LOG_WS_EVENTS
export TZ

go run .
