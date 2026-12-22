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

// Each row stores object counts, slice backing counts, object bytes, and
// slice backing bytes. Each group has one counter per linker index.
func typeAllocRowLen() uintptr {
	return 4 * (uintptr(typeAllocCount) + 1)
}

func typeAllocBytes() uintptr {
	if uintptr(typeAllocCount) >= (^uintptr(0)-physPageSize)/32 {
		throw("type allocation counters too large")
	}
	return alignUp(typeAllocRowLen()*8, physPageSize)
}

func (c *typeAllocStats) initTypeAllocCounts() {
	p := sysAlloc(typeAllocBytes(), &memstats.other_sys)
	if p == nil {
		throw("cannot allocate type allocation counters")
	}
	c.counts = unsafe.Slice((*uint64)(p), typeAllocRowLen())
}

// Called with preemption disabled, once per nonzero allocation request,
// including tiny objects packed into an existing block. size is the span's
// element size, or userSize for tiny allocations. userSize is the original
// allocation request before adding allocator overhead.
func (c *typeAllocStats) recordTypeAlloc(typ *_type, sliceBacking bool, size, userSize uintptr) {
	typeIndex := typeAllocIndex(typ)
	index := int(typeIndex)
	if sliceBacking {
		index += len(c.counts) / 4
	}
	c.counts[index]++
	c.counts[len(c.counts)/2+index] += uint64(size)

	if !traceEnabled() {
		return
	}
	filter := trace.typeAllocHash.Load()
	switch filter {
	case 0:
		return
	case traceTypeAllocUnknown:
		if typeIndex != 0 {
			return
		}
	default:
		if typ == nil || filter != uint64(typ.Hash)+1 {
			return
		}
	}
	tl := traceAcquire()
	if tl.ok() {
		tl.TypeAllocObject(typ, sliceBacking, size, userSize)
		traceRelease(tl)
	}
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

// typeAllocSnapshot clears the counters at the start of an interval and
// copies them at the end. Reserve space for the P count and each row length.
// Allocate before stopping the world, retrying if more Ps came online.
func typeAllocSnapshot(buf []uint64, reset bool) []uint64 {
	stride := int(typeAllocRowLen()) + 1
	for {
		n := GOMAXPROCS(0)
		if n > (int(^uint(0)>>1)-1)/stride {
			throw("type allocation snapshot too large")
		}
		if len(buf) < 1+n*stride {
			buf = make([]uint64, 1+n*stride)
		}
		stw := stopTheWorld(stwTypeAlloc)
		if len(allp) > (len(buf)-1)/stride {
			startTheWorld(stw)
			continue
		}
		n = len(allp)
		buf[0] = uint64(n)
		for i, pp := range allp {
			counts := pp.mcache.typeAllocStats.counts
			if reset {
				clear(counts)
			} else {
				off := 1 + i*stride
				buf[off] = uint64(len(counts))
				copy(buf[off+1:], counts)
			}
		}
		startTheWorld(stw)
		return buf[:1+n*stride]
	}
}
