// errorcheck -0 -d=globalreadslice=1

// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package p

const maxLen = 32

var zeroSlice = make([]int, maxLen, maxLen) // ERROR "read-only global slice zeroSlice"
var reserved = make([]byte, 0, maxLen)      // ERROR "read-only global slice reserved"
var literal = []int{1, 2}                   // ERROR "read-only global slice literal"
var Exported = make([]int, 1)
var bytes = []byte("abc") // ERROR "read-only global slice bytes"
var emptyString = []byte("")
var empty = make([]int, 0)
var assigned = make([]int, 1)
var written = make([]int, 1)
var passed = make([]int, 1)
var aliased = make([]int, 1)
var alias = aliased[:]
var address = make([]int, 1)
var ptr = &address[0]
var cleared = make([]int, 1)
var copied = make([]int, 1)
var generic = make([]int, 1)
var late []int

func init() {
	assigned = nil
	late = make([]int, 1)
}

func modify[T any]() { generic[0]++ }

func use(f func([]int)) {
	zeroSlice := make([]int, 2)
	zeroSlice[0]++
	written[:][0]++
	f(passed)
	clear(cleared)
	copy(copied, literal)
	_ = cap(reserved)
	_ = string(bytes)
}

func read() int {
	for _, x := range zeroSlice {
		return x
	}
	return zeroSlice[0] + len(literal)
}
