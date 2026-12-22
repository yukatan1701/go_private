// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package extra

import (
	"fmt"
	"slices"
)

func (g *globalStat) printGlobalStat(typeHashToName map[typeHash]string) {
	stacks := make([]*globalStack, 0, len(g.globalStacks))
	for _, gs := range g.globalStacks {
		stacks = append(stacks, gs)
	}
	slices.SortStableFunc(stacks, func(x, y *globalStack) int {
		if x.num < y.num {
			return -1
		} else if x.num > y.num {
			return 1
		}
		return 0
	})

	printSizes := func(sizes map[int]int) {
		sorted := make([]int, 0, len(sizes))
		for size := range sizes {
			sorted = append(sorted, size)
		}
		slices.Sort(sorted)
		for _, size := range sorted {
			num := sizes[size]
			fmt.Printf("\t%d bytes: %d objects\n", size, num)
		}
	}

	printStacks := func(stacks map[*globalStack]int) {
		type pair struct {
			stack *globalStack
			num   int
		}
		sorted := make([]pair, 0, len(stacks))
		for st, num := range stacks {
			sorted = append(sorted, pair{st, num})
		}
		slices.SortFunc(sorted, func(x, y pair) int {
			if x.num == y.num {
				if x.stack.hash < y.stack.hash {
					return -1
				} else if x.stack.hash > y.stack.hash {
					return 1
				}
				return 0
			}
			return y.num - x.num
		})
		for i, p := range sorted {
			st, num := p.stack, p.num
			fmt.Printf("Stack %d: %d allocations\n", i, num)
			for j, fr := range st.frames {
				filename := "?"
				if name, ok := g.hashToString[fr.fileHash]; ok {
					filename = name
				}
				fmt.Printf("\t#%d %s    %s:%s\n", j, fr.str, filename, fr.line)
			}
		}
	}

	for _, typ := range g.types {
		name := typeHashToName[typ.hash]
		if name == "" {
			name = "<unknown>"
		}
		fmt.Printf("========== TYPE 0x%x (name=%s): regular objects ==========\n", typ.hash, name)
		fmt.Printf("Object size to number (slot sizes):\n")
		printSizes(typ.objects.slotSizes)
		fmt.Printf("Object size to number (actual sizes):\n")
		printSizes(typ.objects.userSizes)
		fmt.Printf("Object allocation call sites:\n")
		printStacks(typ.objects.stacks)

		fmt.Printf("========== TYPE 0x%x (name=%s): slices ==========\n", typ.hash, name)
		fmt.Printf("Slice size to number (slot sizes):\n")
		printSizes(typ.slices.slotSizes)
		fmt.Printf("Slice size to number (actual sizes):\n")
		printSizes(typ.slices.userSizes)
		fmt.Printf("Slice allocation call sites:\n")
		printStacks(typ.slices.stacks)

	}
}
