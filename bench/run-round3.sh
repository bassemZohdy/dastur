#!/usr/bin/env bash
# Round 3 of the benchmark (bench/BASELINE.md): analytics over a large
# decision store, and rule indexing with the example policies.
#
# Run it from anywhere on a dedicated Linux runner; it needs Go, and for the
# PostgreSQL figures a database that may be filled with 1,000,000 decision
# records (it creates the Studio tables in it):
#
#   DASTUR_BENCH_DATABASE_URL='postgres://user:pass@host:5432/db?sslmode=disable' \
#     bench/run-round3.sh [output-folder]
#
# Without DASTUR_BENCH_DATABASE_URL the analytics scenario uses the memory store,
# which keeps 100,000 records at most; the output says which store ran.
# Results are written to the output folder (default bench/round3-out) as
# Markdown, with the machine description in front of each table.
set -euo pipefail
cd "$(dirname "$0")/.."
out="${1:-bench/round3-out}"
mkdir -p "$out"
if [ -r /proc/cpuinfo ]; then
  cpus="$(nproc), $(grep -m1 'model name' /proc/cpuinfo | cut -d: -f2- | sed 's/^ //')"
else
  cpus="$(sysctl -n hw.ncpu), $(sysctl -n machdep.cpu.brand_string)"
fi
machine="$(uname -srm); $cpus; $(go version)"
{ uname -a; go version; } > "$out/machine.txt"
go build -o "$out/dasturbench" ./bench/cmd/dasturbench

"$out/dasturbench" -scenario analytics -records 1000000 -reps 30 -hardware "$machine" > "$out/analytics.md"
"$out/dasturbench" -scenario examples -examples-time 500ms -examples-rules 10,100,1000,10000 -hardware "$machine" > "$out/examples.md"
echo "written: $out/analytics.md $out/examples.md"
