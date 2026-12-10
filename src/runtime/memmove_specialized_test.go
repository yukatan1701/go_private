// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build (amd64 && !plan9) || arm64

package runtime_test

import (
	"fmt"
	"runtime"
	"testing"
	"unsafe"
)

func TestSpecializedMemmoves(t *testing.T) {
	runtime.SpecializedMemmoves[0].Move(nil, nil, 0)
	for _, entry := range runtime.SpecializedMemmoves {
		t.Run(fmt.Sprintf("%d-%d", entry.Min, entry.Max), func(t *testing.T) {
			for n := entry.Min; n <= entry.Max; n++ {
				for _, offsets := range [][2]int{
					{3, 4}, {4, 3}, // Overlap in both directions for n > 1.
					{3, 18}, {18, 3}, // Wider offsets across loads and stores.
					{3, 3},             // Same address.
					{3, 271}, {271, 3}, // Disjoint, unaligned buffers.
				} {
					dst, src := offsets[0], offsets[1]
					var got [544]byte
					for i := range got {
						got[i] = byte(i*37 + i/7)
					}
					want := got
					copy(want[dst:dst+n], want[src:src+n])
					entry.Move(unsafe.Pointer(&got[dst]), unsafe.Pointer(&got[src]), uintptr(n))
					if got != want {
						t.Fatalf("length %d, dst offset %d, src offset %d: incorrect copy or out-of-range write", n, dst, src)
					}
				}
			}
		})
	}
}
