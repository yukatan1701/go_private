// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build !plan9

package runtime

import "unsafe"

var SpecializedMemmoves = [...]struct {
	Min, Max int
	Move     func(to, from unsafe.Pointer, n uintptr)
}{
	{0, 0, memmove_0},
	{1, 2, memmove_1_2},
	{3, 3, memmove_3},
	{4, 4, memmove_4},
	{5, 7, memmove_5_7},
	{8, 8, memmove_8},
	{9, 16, memmove_9_16},
	{17, 32, memmove_17_32},
	{33, 64, memmove_33_64},
	{65, 128, memmove_65_128},
	{129, 256, memmove_129_256},
}
