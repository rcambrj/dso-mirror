#!/bin/sh
set -eu
exec "${NATIVE_CC:-clang}" --target=armv5te-linux-gnueabi -marm -mfloat-abi=soft -Os -ffreestanding \
  -fomit-frame-pointer -fno-unwind-tables -fno-asynchronous-unwind-tables \
  -nostdlib -static -fuse-ld=lld -Wl,-s,-z,max-page-size=4096,--build-id=none \
  -o "${1:-frame-arm}" "$(dirname "$0")/frame.c"
