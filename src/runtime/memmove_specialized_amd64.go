// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build !plan9

package runtime

import "unsafe"

// The caller must pass a length within the range in the function name.

//go:noescape
func memmove_0(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_1_2(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_3(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_4(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_5_7(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_8(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_9_16(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_17_32(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_33_64(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_65_128(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_129_256(to, from unsafe.Pointer, n uintptr)
