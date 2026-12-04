// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package maphint

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

type workloadMix struct {
	name          string
	small, medium int
}

func (mix workloadMix) size(i int, sizes [3]int) int {
	bucket := (37*i + 17) % batchCount
	switch {
	case bucket < mix.small:
		return sizes[0]
	case bucket < mix.small+mix.medium:
		return sizes[1]
	default:
		return sizes[2]
	}
}

func runHintSweep(b *testing.B, mix workloadMix, hints []int, process func(batch, hint int) uint64) {
	b.Helper()
	for _, hint := range hints {
		b.Run(fmt.Sprintf("mix=%s/hint=%d", mix.name, hint), func(b *testing.B) {
			b.ReportAllocs()
			var checksum uint64
			i := 0
			for b.Loop() {
				checksum += process(i, hint)
				i = (i + 1) % batchCount
			}
			result = checksum
		})
	}
}

type metadataField struct {
	name, value string
}

func BenchmarkRequestMetadata(b *testing.B) {
	for _, mix := range []workloadMix{{"typical", 25, 70}, {"burst", 35, 40}} {
		var requests [batchCount][]metadataField
		for i := range requests {
			distinct := mix.size(i, [3]int{6, 24, 100})
			requests[i] = []metadataField{
				{"Content-Type", "application/json"},
				{"User-Agent", "benchmark-client"},
				{"Accept", "application/json"},
				{"X-Request-ID", strconv.Itoa(i)},
			}
			for j := 4; j < distinct; j++ {
				requests[i] = append(requests[i], metadataField{"X-Attribute-" + strconv.Itoa(j), "enabled"})
			}
			requests[i] = append(requests[i], metadataField{"accept", "text/plain"})
		}
		runHintSweep(b, mix, []int{0, 6, 7, 14, 28, 56, 112}, func(batch, hint int) uint64 {
			return normalizeMetadata(requests[batch], hint)
		})
	}
}

//go:noinline
func normalizeMetadata(fields []metadataField, hint int) uint64 {
	headers := make(map[string]string, hint)
	for _, field := range fields {
		headers[strings.ToLower(field.name)] = field.value
	}
	return uint64(len(headers) + len(headers["content-type"]) + len(headers["accept"]) + len(headers["x-request-id"]))
}

type inventoryItem struct {
	sku   int
	stock uint64
}

func BenchmarkInventoryJoin(b *testing.B) {
	for _, mix := range []workloadMix{{"typical", 20, 65}, {"burst", 10, 25}} {
		var batches [batchCount][]inventoryItem
		var orders [batchCount][]int
		for i := range batches {
			distinct := mix.size(i, [3]int{45, 205, 780})
			batches[i] = make([]inventoryItem, distinct)
			for j := range batches[i] {
				batches[i][j] = inventoryItem{sku: i*1024 + j, stock: uint64(j%20 + 1)}
			}
			orders[i] = make([]int, 2*distinct)
			for j := range orders[i] {
				// Include SKUs absent from this inventory snapshot.
				orders[i][j] = i*1024 + (j*17)%(distinct+distinct/8)
			}
		}
		runHintSweep(b, mix, []int{0, 56, 112, 224, 448, 780, 896}, func(batch, hint int) uint64 {
			return joinInventory(batches[batch], orders[batch], hint)
		})
	}
}

//go:noinline
func joinInventory(items []inventoryItem, orders []int, hint int) uint64 {
	stock := make(map[int]uint64, hint)
	for _, item := range items {
		stock[item.sku] = item.stock
	}
	var filled uint64
	for _, sku := range orders {
		if remaining := stock[sku]; remaining > 0 {
			filled++
			stock[sku] = remaining - 1
		}
	}
	return filled
}

type termStats struct {
	lastDocument int
	documents    uint64
	occurrences  uint64
}

func BenchmarkSearchIndex(b *testing.B) {
	for _, mix := range []workloadMix{{"typical", 60, 30}, {"burst", 20, 35}} {
		var batches [batchCount][]string
		for i := range batches {
			distinct := mix.size(i, [3]int{400, 1450, 2800})
			terms := make([]string, distinct)
			for j := range terms {
				terms[j] = "term-" + strconv.Itoa(j)
			}
			// Spread the vocabulary across documents. Add recurring common
			// terms and repeat each document's first term within that document.
			for start := 0; start < len(terms); start += 32 {
				doc := append([]string{"common", "record"}, terms[start:min(start+32, len(terms))]...)
				doc = append(doc, terms[start], "common")
				batches[i] = append(batches[i], strings.Join(doc, " "))
			}
		}
		runHintSweep(b, mix, []int{0, 448, 896, 1452, 1792, 2688, 2802, 3584}, func(batch, hint int) uint64 {
			return indexDocuments(batches[batch], hint)
		})
	}
}

//go:noinline
func indexDocuments(documents []string, hint int) uint64 {
	index := make(map[string]termStats, hint)
	for i, document := range documents {
		for term := range strings.FieldsSeq(document) {
			stats := index[term]
			if stats.lastDocument != i+1 {
				stats.lastDocument = i + 1
				stats.documents++
			}
			stats.occurrences++
			index[term] = stats
		}
	}
	common := index["common"]
	return uint64(len(index)) + common.documents + common.occurrences
}
