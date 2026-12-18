// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.typealloc

package runtime

var TypeAllocIndex = typeAllocIndex
var TypeAllocGoBytes = gobytes

func TypeAllocTotal(index uint32) uint64 {
	stw := stopTheWorld(stwForTestReadMemStatsSlow)
	var total uint64
	for _, pp := range allp {
		total += pp.mcache.typeAllocStats.counts[index]
	}
	startTheWorld(stw)
	return total
}
