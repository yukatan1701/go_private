// asmcheck -gcflags=-d=instrmemmove=1

// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package codegen

func traceDynamicCopy(dst, src []byte) int {
	// amd64:"CALL.*runtime.traceMemmove", "CALL.*runtime.memmove"
	// 386:"CALL.*runtime.traceMemmove", "CALL.*runtime.memmove"
	return copy(dst, src)
}

func traceSmallCopy(dst, src *[8]byte) {
	// amd64:-"CALL.*runtime.traceMemmove", -"CALL.*runtime.memmove"
	// 386:-"CALL.*runtime.traceMemmove", -"CALL.*runtime.memmove"
	copy(dst[:], src[:])
}

//go:nosplit
func traceNosplitCopy(dst, src []byte) int {
	// amd64:-"CALL.*runtime.traceMemmove", "CALL.*runtime.memmove"
	// 386:-"CALL.*runtime.traceMemmove", "CALL.*runtime.memmove"
	return copy(dst, src)
}
