# Map hint benchmarks

Run these benchmarks with the toolchain built from this checkout. Each workload allocates its aggregation map at one stable source location. The `large90`, `large50`, and `large10` mixes select exactly 90, 50, or 10 large operations in each deterministic cycle of 100.

- **MixedSizeAggregation** counts integer keys and does two lookups. The small and large batches contain 400 and 1500 distinct keys. Unhinted maps typically grow to 512 and 2048 slots.
- **JSONRequestAggregation** decodes a JSON batch, groups records by account, and summarizes the per-account counters. Small and large requests contain 96 and 700 distinct accounts. Duplicate frequency varies within each size. JSON encoding happens before timing.

The following workloads use three size classes and two mixes. The percentages are ordered from smallest to largest.

| Workload | Distinct keys | Typical final slots | Typical mix | Burst mix |
|---|---:|---:|---:|---:|
| **RequestMetadata** normalizes header names, handles a duplicate, and looks up selected fields | 6 / 24 / 100 | 8 / 32 / 128 | 25% / 70% / 5% | 35% / 40% / 25% |
| **InventoryJoin** indexes a stock snapshot and fulfills orders with a mix of hits and misses | 45 / 205 / 780 | 64 / 256 / 1024 | 20% / 65% / 15% | 10% / 25% / 65% |
| **SearchIndex** tokenizes documents and counts per-term document frequency and occurrences | 402 / 1452 / 2802 | 512 / 2048 / 4096 | 60% / 30% / 10% | 20% / 35% / 45% |

Slot counts describe unhinted maps. Hash distribution can affect the exact growth sequence. Search indexing can pass through 3072 slots during a table split on the way to 4096. The hint sweep includes 2688 entries, corresponding to 3072 slots at 7/8 load, to show what the constructor actually allocates for that hint.

The explicit hints are entry counts. The profile stores slot capacities, which this compiler converts to entry hints using its 7/8 load target. For example, a predicted capacity of 2048 becomes `make` hint 1792.

## Train and measure

From the checkout root, after building the toolchain:

```sh
export GOROOT="$PWD"
export PATH="$GOROOT/bin:$PATH"
cd src
bench=./cmd/compile/internal/test/testdata/pgo/maphint
work=$(mktemp -d)

GODEBUG=tracemap=1 ../bin/go test -run='^$' \
    -bench='./mix=(large90|typical)$/hint=0$' -benchtime=300x \
    -trace="$work/map.trace" "$bench"

../bin/go tool trace -profextra=map "$work/map.trace" \
    > "$work/map.prof" 2> "$work/profile.log"

GODEBUG=tracemap=0 ../bin/go test -run='^$' -bench=. \
    -benchtime=300x -count=5 "$bench" > "$work/fixed.txt"

GODEBUG=tracemap=0 ../bin/go test -run='^$' -bench='./.*/hint=0$' \
    -benchtime=300x -count=5 \
    -gcflags="-mapprofile=$work/map.prof -d=pgoslicedebug=1" "$bench" \
    > "$work/profiled.txt" 2> "$work/compiler.log"
```

Check the compiler output for `found makemap statistics` at the sites selected by the profiler. Compare the profiled `hint=0` rows with the unprofiled `hint=0` and explicit-hint rows for the same workload and mix. The profiled rows retain the `hint=0` label because it describes the input passed by the benchmark. The compiler can replace the hint at that allocation site.

Compare `ns/op`, `B/op`, and `allocs/op` across repetitions. Use a fixed iteration count that is a multiple of 100 so every measurement sees the exact mix. The `large50`, `large10`, and `burst` rows show how a profile trained on a different distribution behaves.
