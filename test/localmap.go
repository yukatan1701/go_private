// errorcheck -0 -d=debuglocalmap=1

// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package p

func read(k int) bool {
	const size = 1 << 3
	m := map[int]int{0: size, 1 + 1: 3} // ERROR "local map m in read is read-only after initialization"
	for key := range m {
		if key == k {
			return true
		}
	}
	_, ok := m[k]
	return ok && len(m) > 0 && nil != m
}

func boxed(k string) any {
	var m = map[string]any{"key": 42} // ERROR "local map m in boxed is read-only after initialization"
	return m[k]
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
