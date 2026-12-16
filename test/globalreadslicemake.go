// errorcheck -0 -d=globalreadslice=2

// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package p

const maxLen = 32

var zeroSlice = make([]int, maxLen, maxLen) // ERROR "read-only global slice zeroSlice"
var reserved = make([]byte, 0, maxLen)      // ERROR "read-only global slice reserved"
var literal = []int{0, 0}
var bytes = []byte("abc")
var written = make([]int, maxLen)

func read() {
	written[0] = zeroSlice[0] + cap(reserved) + literal[0] + int(bytes[0])
}
