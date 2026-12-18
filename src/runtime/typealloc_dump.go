// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.typealloc

package runtime

import (
	"internal/byteorder"
	"internal/runtime/atomic"
	"internal/runtime/exithook"
	"unsafe"
)

// Automatic collection is reserved during runtime initialization, before
// application code can start a profile.
const (
	typeAllocIdle = iota
	typeAllocWaiting
	typeAllocActive
	typeAllocWriting
)

var typeAllocAuto struct {
	state atomic.Uint32
	done  chan struct{}
	buf   []uint64
}

//go:linkname pprofTypeAllocSnapshot runtime/pprof.typeAllocSnapshot
func pprofTypeAllocSnapshot(buf []uint64, reset bool) []uint64 {
	if typeAllocAuto.state.Load() != typeAllocIdle {
		return nil
	}
	return typeAllocSnapshot(buf, reset)
}

func init() {
	if debug.typealloc != 1 || isSecureMode() {
		return
	}
	if !canCreateFile {
		println("runtime: typealloc file output unavailable on this platform")
		return
	}
	if debug.typeallocdelay < 0 || debug.typeallocduration < 0 {
		println("runtime: typeallocdelay and typeallocduration must be nonnegative")
		return
	}
	typeAllocAuto.done = make(chan struct{})
	if debug.typeallocdelay > 0 {
		typeAllocAuto.state.Store(typeAllocWaiting)
	} else {
		// Include allocations made during runtime startup.
		typeAllocAuto.state.Store(typeAllocActive)
	}
	exithook.Add(exithook.Hook{F: finishTypeAlloc, RunOnFailure: true})
	if debug.typeallocdelay > 0 || debug.typeallocduration > 0 {
		go runTypeAlloc()
	}
}

func runTypeAlloc() {
	if debug.typeallocdelay > 0 {
		timeSleep(int64(debug.typeallocdelay) * 1e9)
		typeAllocAuto.buf = typeAllocSnapshot(nil, true)
		typeAllocAuto.state.Store(typeAllocActive)
	}
	if debug.typeallocduration > 0 {
		timeSleep(int64(debug.typeallocduration) * 1e9)
		finishTypeAlloc()
	}
}

func finishTypeAlloc() {
	if !typeAllocAuto.state.CompareAndSwap(typeAllocActive, typeAllocWriting) {
		// If the timer fired first, wait for the file to close before exit.
		if typeAllocAuto.state.Load() == typeAllocWriting {
			<-typeAllocAuto.done
		}
		return
	}
	if !writeTypeAllocDump(typeAllocSnapshot(typeAllocAuto.buf, false)) {
		println("runtime: failed to write typealloc.bin")
	}
	typeAllocAuto.buf = nil
	typeAllocAuto.state.Store(typeAllocIdle)
	close(typeAllocAuto.done)
}

// Match runtime/pprof.WriteTypeAlloc without depending on os or encoding/binary.
func writeTypeAllocDump(buf []uint64) bool {
	name := "typealloc.bin\x00"
	fd := create(unsafe.StringData(name), 0600)
	if fd < 0 {
		return false
	}
	var block [4096]byte
	for len(buf) > 0 {
		n := min(len(buf), len(block)/8)
		for i, v := range buf[:n] {
			byteorder.LEPutUint64(block[i*8:], v)
		}
		for off := 0; off < n*8; {
			written := write(uintptr(fd), unsafe.Pointer(&block[off]), int32(n*8-off))
			if written <= 0 {
				closefd(fd)
				return false
			}
			off += int(written)
		}
		buf = buf[n:]
	}
	return closefd(fd) == 0
}
