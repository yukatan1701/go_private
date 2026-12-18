// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.typealloc

package runtime

import "internal/abi"

var TypeAllocIndex = typeAllocIndex
var TypeAllocGoBytes = gobytes

func TypeAllocHchanIndex() uint32 { return typeAllocIndex(abi.TypeFor[hchan]()) }

func TypeAllocTotal(index uint32) uint64 { return typeAllocTotal(index, false) }

func TypeAllocSliceTotal(index uint32) uint64 { return typeAllocTotal(index, true) }

func typeAllocTotal(index uint32, sliceBacking bool) uint64 {
	stw := stopTheWorld(stwForTestReadMemStatsSlow)
	var total uint64
	for _, pp := range allp {
		counts := pp.mcache.typeAllocStats.counts
		offset := int(index)
		if sliceBacking {
			offset += len(counts) / 2
		}
		total += counts[offset]
	}
	startTheWorld(stw)
	return total
}

func TypeAllocBuildTypeAssertCache() *abi.TypeAssertCache {
	return buildTypeAssertCache(&emptyTypeAssertCache, abi.TypeFor[int](), nil)
}

func TypeAllocBuildInterfaceSwitchCache() *abi.InterfaceSwitchCache {
	return buildInterfaceSwitchCache(&emptyInterfaceSwitchCache, abi.TypeFor[int](), 0, nil)
}

func TypeAllocItabTableIndex() uint32 { return typeAllocIndex(abi.TypeFor[itabTableType]()) }

func TypeAllocNewItabTable() { newItabTable(2 * itabInitSize) }
