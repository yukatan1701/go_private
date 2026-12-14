// errorcheck -0 -d=debuglocalmap=1

// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package p

func read(k int) bool {
	const size = 1 << 3
	m := map[int]int{0: size, 1 + 1: 3} // ERROR "local map m in read is read-only after initialization .*zero-based consecutive keys: false"
	for key := range m {
		if key == k {
			return true
		}
	}
	_, ok := m[k]
	return ok && len(m) > 0 && nil != m
}

func boxed(k string) any {
	var m = map[string]any{"key": 42} // ERROR "local map m in boxed is read-only after initialization .*zero-based consecutive keys: false"
	return m[k]
}

func sequences(k uint64) int {
	type key uint64
	dense := map[key]int{2: 5, 0: 6, 1: 7}      // ERROR "local map dense in sequences .*zero-based consecutive keys: true"
	shifted := map[uint64]int{2: 6, 1: 7}       // ERROR "local map shifted in sequences .*zero-based consecutive keys: false"
	negative := map[int]int{-1: 7, 0: 8}        // ERROR "local map negative in sequences .*zero-based consecutive keys: false"
	large := map[uint64]int{0: 7, 1<<64 - 1: 8} // ERROR "local map large in sequences .*zero-based consecutive keys: false"
	empty := map[int]int{}                      // ERROR "local map empty in sequences .*zero-based consecutive keys: false"
	return dense[key(k)] + shifted[k] + negative[int(k)] + large[k] + empty[int(k)]
}

func dynamic(k, v int) int {
	keys := map[int]int{k: 1}
	values := map[int]int{1: v}
	return keys[k] + values[k]
}

func mutate(k int) int {
	put := map[int]int{1: 2}
	put[k] = 3
	count := map[int]int{1: 2}
	count[k]++
	deleted := map[int]int{1: 2}
	delete(deleted, k)
	cleared := map[int]int{1: 2}
	clear(cleared)
	reassigned := map[int]int{1: 2}
	reassigned = map[int]int{3: 4}
	ranged := map[int]int{1: 2}
	for ranged[k] = range put {
	}
	return put[k] + count[k] + deleted[k] + cleared[k] + reassigned[k] + ranged[k]
}

func readMap(m map[int]int) int {
	return m[1]
}

func passed() int {
	m := map[int]int{1: 2}
	return readMap(m)
}

func capture() func() int {
	m := map[int]int{1: 2}
	return func() int { return m[1] }
}

func alias() int {
	m := map[int]int{1: 2}
	a := m
	return a[1]
}

func boxedMap() any {
	m := map[int]int{1: 2}
	return m
}
