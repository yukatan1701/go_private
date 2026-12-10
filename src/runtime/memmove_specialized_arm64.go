// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package runtime

import "unsafe"

// The caller must pass a length within the range in the function name.

//go:noescape
func memmove_0(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_1(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_2_3(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_4_7(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_8_16(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_17_32(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_33_64(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_65_96(to, from unsafe.Pointer, n uintptr)

//go:noescape
func memmove_97_128(to, from unsafe.Pointer, n uintptr)
