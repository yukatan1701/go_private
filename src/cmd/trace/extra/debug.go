// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package extra

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
)

const (
	debug          = 2
	debugFindBest  = debug > 1
	maxPrintFrames = 5
	separator      = "-------------------------------\n"
)

func printDebug(format string, values ...any) {
	fmt.Fprintf(os.Stderr, format, values...)
}

// multistackChainNumber returns the number of chains that span multiple stacks,
// and the length of the longest such chain.
func (s *stack) multistackChainNumber() (num int, maxLen int) {
	for _, ch := range s.chains {
		if len(ch.stackSeq) > 1 {
			num++
			if len(ch.stackSeq) > maxLen {
				maxLen = len(ch.stackSeq)
			}
		}
	}
	return
}

func (s *stack) printStackSequences() {
	type pair struct {
		str string
		num int
	}
	var b strings.Builder
	seqs := make(map[string]int)
	for _, ch := range s.chains {
		for _, stackId := range ch.stackSeq {
			b.WriteString(strconv.Itoa(int(stackId)))
			b.WriteByte(' ')
		}
		str := b.String()
		seqs[str]++
		b.Reset()
	}
	strs := make([]pair, 0, len(seqs))
	for str, num := range seqs {
		strs = append(strs, pair{str, num})
	}
	slices.SortFunc(strs, func(p1, p2 pair) int {
		return p2.num - p1.num
	})
	for _, p := range strs {
		printDebug("\t[%s]->%d\n", p.str, p.num)
	}
}

func (k traceMapAssignKind) String() string {
	switch k {
	case traceMapAssignUnknown:
		return "unknown"
	case traceMapAssign32:
		return "32"
	case traceMapAssign32ptr:
		return "32ptr"
	case traceMapAssign64:
		return "64"
	case traceMapAssign64ptr:
		return "64ptr"
	case traceMapAssignString:
		return "string"
	default:
		return "other"
	}
}

func (g *globalStat) printGenerationStat(gen *generation) {
	stacksByNum := make([]*stack, 0, len(gen.stacks))
	for _, st := range gen.stacks {
		stacksByNum = append(stacksByNum, st)
	}
	slices.SortFunc(stacksByNum, func(x, y *stack) int {
		if y.num == x.num {
			return int(x.id) - int(y.id)
		} else if y.num < x.num {
			return 1
		}
		return -1
	})
	printDebug("GENERATION=%d\n", gen.id)
	for _, st := range stacksByNum {
		multistackChains, maxLen := st.multistackChainNumber()
		printDebug(separator)
		printDebug("Stack %d (num=%d, hash=%d, chain num=%d, multistack chains=%d, maxlen=%d, intermediate=%v):\n",
			st.id, st.num, st.hash, len(st.chains), multistackChains, maxLen, st.intermediate)
		if multistackChains > 0 {
			printDebug("Multistacks:\n")
			st.printStackSequences()
		}
		maxFrames := maxPrintFrames
		if len(st.frames) < maxFrames {
			maxFrames = len(st.frames)
		}
		for _, fr := range st.frames[:maxFrames] {
			filehash := gen.stringIdToHash[fr.fileId]
			funchash := gen.stringIdToHash[fr.funcId]
			printDebug("\t%s:%s    %s:%s\n", g.hashToString[funchash], fr.line, g.hashToString[filehash], fr.line)
		}
		if maxFrames < len(st.frames) {
			printDebug("\t...\n")
		}

		if len(st.chains) > 0 {
			printDebug("Slice info:\n")
			startCapToNum := make(map[int]int)
			for _, ch := range st.chains {
				startCapToNum[ch.startCap]++
			}
			startCaps := make([]int, 0, len(startCapToNum))
			for c := range startCapToNum {
				startCaps = append(startCaps, c)
			}
			slices.Sort(startCaps)
			printDebug("StartCap -> Number:\n")
			for _, c := range startCaps {
				printDebug("\t%d->%d\n", c, startCapToNum[c])
			}
			newCaps := make([]int, 0, len(st.newCaps))
			for nc := range st.newCaps {
				newCaps = append(newCaps, nc)
			}
			slices.Sort(newCaps)
			printDebug("NewCap -> Number:\n")
			nums := make([]int, 0, len(newCaps))
			for _, newcap := range newCaps {
				number := st.newCaps[newcap]
				nums = append(nums, number)
				printDebug("\t%d -> %d\n", newcap, number)
			}
		}
		if len(st.maps) > 0 {
			printDebug("Map info:\n")
			caps := make(map[uint64]uint64)
			kinds := make(map[traceMapAssignKind]uint64)
			//keys := make(map[])
			for _, info := range st.maps {
				caps[info.endCap]++
				kinds[info.kind]++
			}
			capsSorted := make([]uint64, 0, len(caps))
			for cap := range caps {
				capsSorted = append(capsSorted, cap)
			}
			slices.Sort(capsSorted)
			printDebug("Cap -> number:\n")
			for _, c := range capsSorted {
				num := caps[c]
				printDebug("\t%d -> %d\n", c, num)
			}
			kindsSorted := make([]traceMapAssignKind, 0, len(kinds))
			for kind := range kinds {
				kindsSorted = append(kindsSorted, kind)
			}
			slices.Sort(kindsSorted)
			printDebug("Kind -> number:\n")
			for _, kind := range kindsSorted {
				printDebug("\t%v -> %d\n", kind, kinds[kind])
			}
		}
		if len(st.newCaps) > 0 {
			printDebug("Memmove length info:\n")
			length := make([]int, 0, len(st.newCaps))
			for ln := range st.newCaps {
				length = append(length, ln)
			}
			slices.Sort(length)
			for _, ln := range length {
				printDebug("\t%d -> %d\n", ln, st.newCaps[ln])
			}
		}
	}
}

func (g *globalStat) printGlobalStat() {
	stacks := make([]*globalStack, 0, len(g.globalStacks))
	for _, gs := range g.globalStacks {
		stacks = append(stacks, gs)
	}
	slices.SortStableFunc(stacks, func(x, y *globalStack) int {
		if x.num < y.num {
			return 1
		} else if x.num > y.num {
			return -1
		}
		return 0
	})
	printDebug("MERGED STATISTICS\n")
	for i, gs := range stacks {
		printDebug(separator)
		printDebug("Stack %d (num=%d, hash=%d, unique chain num=%d):\n", i, gs.num, gs.hash, len(gs.chains))
		maxFrames := maxPrintFrames
		if len(gs.frames) < maxFrames {
			maxFrames = len(gs.frames)
		}
		for _, fr := range gs.frames[:maxFrames] {
			fileHash := fr.fileHash
			printDebug("\t%s    %s:%s\n", fr.str, g.hashToString[fileHash], fr.line)
		}
		if maxFrames < len(gs.frames) {
			printDebug("\t...\n")
		}
		caps := make([]int, 0, len(gs.newCaps))
		for nc := range gs.newCaps {
			caps = append(caps, nc)
		}
		slices.Sort(caps)
		nums := make([]int, 0, len(caps))
		var totalAllocated, totalAllocations int
		for _, newcap := range caps {
			number := gs.newCaps[newcap]
			nums = append(nums, number)
			printDebug("%d -> %d\n", newcap, number)
			totalAllocated += newcap * number
			totalAllocations += number
		}
		if len(gs.maps) > 0 {
			printDebug("Maps:\n")
			for typehash, chains := range gs.maps {
				typ := "unknown"
				if g.types != nil {
					if tinfo, ok := g.types[uint64(typehash)]; ok {
						typ = tinfo.Name
					}
				}
				printDebug("Type %s (hash=%d):\n", typ, typehash)
				for ch, allocs := range chains {
					printDebug("\t%d -> %d [total=%d]: allocs/chain=%d, elems/chain=%d\n",
						ch.startCap, ch.endCap, allocs.numChains, allocs.allocsPerChain, allocs.elemsPerChain)
				}
				/*printDebug("\tassigns: %d\n", info.assignNum)
				printDebug("\tkeys: %d\n", len(info.keys))
				printDebug("\tmax capacity: %d\n", info.capacities)
				printDebug("\tlengths: %+v\n", info.lengths)*/
			}
		}
		if len(gs.newCaps) > 0 {
			printDebug("Memmove length info:\n")
			length := make([]int, 0, len(gs.newCaps))
			for ln := range gs.newCaps {
				length = append(length, ln)
			}
			slices.Sort(length)
			for _, ln := range length {
				printDebug("\t%d -> %d\n", ln, gs.newCaps[ln])
			}
		}
	}
	printDebug(separator)
}

func (gs *globalStat) printTrimmedStack(st *trimmedStack) {
	printDebug("Stack %d (num=%d, chain num=%d):\n", st.hash, st.num, st.totalChains)
	for _, fr := range st.frames {
		fileHash := fr.fileHash
		printDebug("\t%s    %s:%s\n", fr.str, gs.hashToString[fileHash], fr.line)
	}
	if st.stat == nil {
		printDebug("WARNING: no sorted global chains in the trimmed stack.\n")
		return
	}
	sorted := make([]int, 0, len(st.stat))
	for c := range st.stat {
		sorted = append(sorted, c)
	}
	slices.Sort(sorted)
	for _, c := range sorted {
		chains := st.stat[c]
		for _, ch := range chains {
			allocs := st.chains[ch]
			printDebug("\t%d -> %d: %d chains (allocs/chain=%d, elems/chain=%d, total_allocs=%d, total_elems=%d)\n",
				ch.startCap, ch.endCap, allocs.numChains, allocs.allocsPerChain, allocs.elemsPerChain, allocs.totalAllocs, allocs.totalElems)
		}
		printDebug("===")
	}

	printDebug(separator)
}

type tableRow struct {
	chainNum int
	startCap int
	endCap   int
	callSite string
}

func (gs *globalStat) addStacksToTable(stacks []*trimmedStack) {
	// total_chains,start_cap,end_cap,callsite
	rows := make([]tableRow, 0)
	for _, st := range stacks {
		strs := make([]string, 0, len(st.frames))
		for _, fr := range st.frames {
			strs = append(strs, fr.str)
		}
		str := strings.Join(strs, "|")
		for _, chs := range st.stat {
			for _, ch := range chs {
				allocs := st.chains[ch]
				row := tableRow{
					chainNum: allocs.numChains,
					startCap: ch.startCap,
					endCap:   ch.endCap,
					callSite: str,
				}
				rows = append(rows, row)
			}
		}
	}
	slices.SortFunc(rows, func(x, y tableRow) int {
		if x.chainNum == y.chainNum {
			if x.startCap == y.startCap {
				if x.endCap == y.endCap {
					if x.callSite > y.callSite {
						return 1
					} else if x.callSite < y.callSite {
						return -1
					}
					return 0
				}
				return x.endCap - y.endCap
			}
			return x.startCap - y.startCap
		}
		return y.chainNum - x.chainNum
	})
	var b bytes.Buffer
	for _, row := range rows {
		fmt.Fprintf(&b, "%d,%d,%d,%s\n", row.chainNum, row.startCap, row.endCap, row.callSite)
	}
	gs.table.Write(b.Bytes())
}
