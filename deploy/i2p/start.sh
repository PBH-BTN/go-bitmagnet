#!/bin/sh
set -eu

# Keep SAM, I2CP and the console in the shared loopback namespace.
export IP_ADDR=127.0.0.1

# Java I2P copies the template on first run, then splits client settings
# into individual files and renumbers each service as clientApp.0.
enable_sam() {
    file=$1
    id=$(sed -n 's/^clientApp\.\([0-9][0-9]*\)\.main=net\.i2p\.sam\.SAMBridge$/\1/p' "$file")
    case "$id" in
        ''|*[!0-9]*) echo "Cannot locate SAMBridge in $file" >&2; exit 1 ;;
    esac
    sed -i "s/^clientApp\\.$id\\.startOnLoad=.*/clientApp.$id.startOnLoad=true/" "$file"
    grep -Fqx "clientApp.$id.startOnLoad=true" "$file"
}

enable_sam "$I2P_DIR_BASE/clients.config"
if [ -f "$I2P_DIR_CONFIG/clients.config" ]; then
    enable_sam "$I2P_DIR_CONFIG/clients.config"
fi
for cfg in "$I2P_DIR_CONFIG"/clients.config.d/*net.i2p.sam.SAMBridge*.config; do
    if [ -f "$cfg" ]; then
        enable_sam "$cfg"
    fi
done

# Lets CI validate the upstream file layout in an offline disposable container.
if [ "${1-}" = "--check-only" ]; then
    test -x /entrypoint/entrypoint.sh
    test -f "$I2P_DIR_BASE/lib/sam.jar"
    exit 0
fi
exec /entrypoint/entrypoint.sh
