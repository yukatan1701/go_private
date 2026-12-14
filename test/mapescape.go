// errorcheck -0 -d=debugmapescape=1

// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.swissmap

package p

func large(key int) int {
	m := make(map[int]int, 64) // ERROR "non-escaping map requests heap-backed storage at initialization .*hint 64"
	m[key] = 1
	return m[key]
}

func literal(key int) int {
	m := map[int]int{0: 0, 1: 1, 2: 2, 3: 3, 4: 4, 5: 5, 6: 6, 7: 7, 8: 8} // ERROR "non-escaping map requests heap-backed storage at initialization .*hint 9"
	return m[key]
}

func smallAndDynamic(key, hint int) int {
	small := make(map[int]int, 8)
	dynamic := make(map[int]int, hint)
	small[key] = 1
	dynamic[key] = 2
	return small[key] + dynamic[key]
}

func escaping() map[int]int {
	return make(map[int]int, 64)
}
