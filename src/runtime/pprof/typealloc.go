// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.typealloc

package pprof

import (
	"encoding/binary"
	"errors"
	"io"
	"sync"
	"time"
)

var typeAllocMu sync.Mutex

// ErrTypeAllocBusy indicates that a type allocation profile is already active.
var ErrTypeAllocBusy = errors.New("type allocation profile already in use")

// Implemented in runtime.
func typeAllocSnapshot(buf []uint64, reset bool) []uint64

// WriteTypeAlloc collects allocation requests for d and writes little-endian
// uint64 values: the P count, then for each P its counter count and counters
// in linker index order. Each P's counters contain a group for object
// allocation counts, a group for slice backing allocation counts, and then
// the corresponding groups for allocator slot bytes. Tiny requests count
// the full tiny slot even when shared. Each group starts with index zero
// for unknown types. Closing done during collection cancels the
// request without writing a profile.
func WriteTypeAlloc(w io.Writer, d time.Duration, done <-chan struct{}) error {
	if !typeAllocMu.TryLock() {
		return ErrTypeAllocBusy
	}
	defer typeAllocMu.Unlock()

	buf := typeAllocSnapshot(nil, true)
	if buf == nil {
		return ErrTypeAllocBusy
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
	}
	buf = typeAllocSnapshot(buf, false)

	// Encode in chunks to avoid allocating a second copy of the dump.
	var block [4096]byte
	for len(buf) > 0 {
		n := min(len(buf), len(block)/8)
		for i, v := range buf[:n] {
			binary.LittleEndian.PutUint64(block[i*8:], v)
		}
		if _, err := w.Write(block[:n*8]); err != nil {
			return err
		}
		buf = buf[n:]
	}
	return nil
}
