// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.typealloc

package runtime

import "unsafe"

// typeAllocCount is initialized by the linker. Slot zero is for untyped
// allocations and types outside the executable's static type metadata.
var typeAllocCount uint32

type typeAllocStats struct {
	counts []uint64
}

func typeAllocBytes() uintptr {
	if uintptr(typeAllocCount) >= (^uintptr(0)-physPageSize)/8 {
		throw("type allocation counters too large")
	}
	return alignUp((uintptr(typeAllocCount)+1)*8, physPageSize)
}

func (c *typeAllocStats) initTypeAllocCounts() {
	p := sysAlloc(typeAllocBytes(), &memstats.other_sys)
	if p == nil {
		throw("cannot allocate type allocation counters")
	}
	c.counts = unsafe.Slice((*uint64)(p), uintptr(typeAllocCount)+1)
}

// Called with preemption disabled, once per nonzero allocation request,
// including tiny objects packed into an existing block.
func (c *typeAllocStats) recordTypeAlloc(typ *_type) {
	c.counts[typeAllocIndex(typ)]++
}

func typeAllocIndex(typ *_type) uint32 {
	addr := uintptr(unsafe.Pointer(typ))
	// Reflect can construct a type by copying a static descriptor.
	if firstmoduledata.types <= addr && addr < firstmoduledata.etypes {
		return typ.Index[0]
	}
	return 0
}

// procresize retires Ps with the world stopped. Preserve their counts on P 0.
func (c *typeAllocStats) releaseTypeAllocCounts() {
	counts := c.counts
	dst := allp[0].mcache.typeAllocStats.counts
	for i, v := range counts {
		dst[i] += v
	}
	sysFree(unsafe.Pointer(&counts[0]), typeAllocBytes(), &memstats.other_sys)
	c.counts = nil
}
