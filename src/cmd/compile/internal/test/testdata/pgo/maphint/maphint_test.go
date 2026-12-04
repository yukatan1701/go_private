// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package maphint

import (
	"encoding/json"
	"fmt"
	"strconv"
	"testing"
)

const batchCount = 100

var result uint64

// largeBatch interleaves the two sizes in a deterministic 100-operation cycle.
func largeBatch(i, largePercent int) bool {
	return (37*i+17)%batchCount < largePercent
}

var mixes = []struct {
	name         string
	largePercent int
}{
	{"large90", 90},
	{"large50", 50},
	{"large10", 10},
}

func BenchmarkMixedSizeAggregation(b *testing.B) {
	for _, mix := range mixes {
		var batches [batchCount][]int
		for i := range batches {
			distinct := 400
			if largeBatch(i, mix.largePercent) {
				distinct = 1500
			}
			batches[i] = make([]int, 2*distinct)
			for j := range batches[i] {
				batches[i][j] = i*2048 + j%distinct
			}
		}

		for _, hint := range []int{0, 400, 448, 896, 1500, 1792} {
			b.Run(fmt.Sprintf("mix=%s/hint=%d", mix.name, hint), func(b *testing.B) {
				b.ReportAllocs()
				var checksum uint64
				i := 0
				for b.Loop() {
					checksum += aggregate(batches[i], hint)
					i = (i + 1) % batchCount
				}
				result = checksum
			})
		}
	}
}

// Keep the allocation site stable across training and measurement builds.
//
//go:noinline
func aggregate(keys []int, hint int) uint64 {
	counts := make(map[int]int, hint)
	for _, key := range keys {
		counts[key]++
	}
	return uint64(len(counts) + counts[keys[0]] + counts[keys[len(keys)-1]])
}

type record struct {
	Account string `json:"account"`
	Bytes   uint64 `json:"bytes"`
}

type accountStats struct {
	Requests uint64
	Bytes    uint64
}

func BenchmarkJSONRequestAggregation(b *testing.B) {
	for _, mix := range mixes {
		var requests [batchCount][]byte
		for i := range requests {
			distinct := 96
			if largeBatch(i, mix.largePercent) {
				distinct = 700
			}
			// Duplicate frequency varies within both request sizes.
			records := make([]record, distinct*(1+i%3))
			for j := range records {
				records[j] = record{
					Account: "account-" + strconv.Itoa(i*1024+j%distinct),
					Bytes:   uint64(64 + j%1400),
				}
			}
			var err error
			requests[i], err = json.Marshal(records)
			if err != nil {
				b.Fatal(err)
			}
		}

		for _, hint := range []int{0, 96, 112, 224, 448, 700, 896} {
			b.Run(fmt.Sprintf("mix=%s/hint=%d", mix.name, hint), func(b *testing.B) {
				b.ReportAllocs()
				var checksum uint64
				i := 0
				for b.Loop() {
					sum, err := aggregateRequest(requests[i], hint)
					if err != nil {
						b.Fatal(err)
					}
					checksum += sum
					i = (i + 1) % batchCount
				}
				result = checksum
			})
		}
	}
}

//go:noinline
func aggregateRequest(data []byte, hint int) (uint64, error) {
	var records []record
	if err := json.Unmarshal(data, &records); err != nil {
		return 0, err
	}
	totals := make(map[string]accountStats, hint)
	for _, r := range records {
		stats := totals[r.Account]
		stats.Requests++
		stats.Bytes += r.Bytes
		totals[r.Account] = stats
	}
	checksum := uint64(len(totals))
	for _, stats := range totals {
		checksum += stats.Requests + stats.Bytes
	}
	return checksum, nil
}
