#!/usr/bin/env bash
# Called only by run.py after checking the upstream archive in a fresh workspace.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd -P)"
prefix="$PWD/pg"
[[ "$EUID" != 0 && ! -e "$prefix" && ! -e postgresql-18.7 ]]
tar -xjf source.tar.bz2
cd postgresql-18.7
patch -p1 --fuzz=0 < "$here/postgres-18.7.patch"
./configure --prefix="$prefix" --without-icu --without-llvm --without-readline \
    --without-zlib CFLAGS="-O2 -g0" > ../configure.log
make -s -j4
make -s install
config="$prefix/bin/pg_config"
cc -shared -fPIC -O2 -Wall -I"$("$config" --includedir-server)" "$here/waitlab.c" \
    -o "$("$config" --pkglibdir)/waitlab.so"
