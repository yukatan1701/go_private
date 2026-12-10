// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package runtime

import "unsafe"

var SpecializedMemmoves = [...]struct {
	Min, Max int
	Move     func(to, from unsafe.Pointer, n uintptr)
}{
	{0, 0, memmove_0},
	{1, 1, memmove_1},
	{2, 3, memmove_2_3},
	{4, 7, memmove_4_7},
	{8, 16, memmove_8_16},
	{17, 32, memmove_17_32},
	{33, 64, memmove_33_64},
	{65, 96, memmove_65_96},
	{97, 128, memmove_97_128},
}
