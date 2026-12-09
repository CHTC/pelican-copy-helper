#!/bin/sh
# Executable for the copy job. The input object is staged as transfer.dat.
# By default this is a no-op; with --checksum it writes the SHA-256 of
# transfer.dat to transfer.dat.sha256sum.
set -eu

checksum=0
for arg in "$@"; do
    case "$arg" in
        --checksum) checksum=1 ;;
        *) echo "process.sh: unknown argument: $arg" >&2; exit 2 ;;
    esac
done

if [ "$checksum" = 1 ]; then
    sha256sum transfer.dat > transfer.dat.sha256sum
fi
