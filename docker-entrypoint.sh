#!/bin/sh
set -eu

# Start as root only long enough to make a bind-mounted data directory usable
# by the unprivileged service user, then drop privileges. A freshly created
# ./data directory is commonly owned by root:root (for example when Docker
# creates it automatically), which a non-root process could not write to.
data_dir="${SITE_DATA:-/data}"

if [ "$(id -u)" = "0" ]; then
    mkdir -p "$data_dir"
    chown -R site:site "$data_dir"
    exec su-exec site:site /usr/local/bin/site "$@"
fi

exec /usr/local/bin/site "$@"
