// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package extra

import (
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
)

// Each generation has its own indices for stacks, frames, and strings, and a
// single generation is not enough to draw conclusions. To compare the same
// entities across generations, we do the following:
//
// 1. Match each string (function name, file name) with its hash.
// 2. Represent a frame as a "func_name:line" string and hash it. The resulting
//    hash identifies the frame across all generations (a "global frame").
// 3. Represent a stack as a concatenation of its frame strings and hash it.
//    This hash identifies the stack across generations (a "global stack").
//
// A call graph would be awkward to use instead of the string representation.
// Consider the following example:
//
// A ──┐     ┌──> E
//     ├──C──┤
// B ──┘     └──> F
//
// If calls to E and F are indirect and share a call site in function C, then
// attaching chain information to edges makes it hard to distinguish the path
// `A->C->E` from `A->C->F`, or `B->C->F` from `B->C->E`. It is possible, but
// requires a complicated graph structure. Linking stacks and frames by hash is
// clearer.
//
// We then merge chain statistics. Unlike a generation chain, a global chain
// combines capacity information (in globalChain) with allocation information
// (in the associated allocInfo).
//
// Finally, we compute optimal capacities for each call stack at each supported
// depth (see the comment in profile.go). At depth=0, for example, we merge all
// stacks that share the same top frame into a "trimmed stack" of length 1 and
// find the best solution for each. At depth=1 we merge stacks with the same top
// two frames and find the best solution for the resulting length-2 trimmed
// stacks, and so on. This supports context-sensitive decisions and inlining.

type globalStack struct {
	hash    stackHash
	frames  []*globalFrame
	chains  map[globalChain]*allocInfo
	num     uint
	newCaps map[int]int // number of times each new capacity appeared across all chains
	// typehash -> info
	maps  map[typeHash]map[globalChain]*allocInfo
	hints map[uint64]uint64
	//lengths map[uintptr]int
}

type globalFrame struct {
	hash     frameHash
	funcHash funcHash
	fileHash stringHash
	line     string
	str      string
}

// A global chain is represented as a pair {startCap, endCap}.
//
// The end capacity alone might seem sufficient, but the start capacity matters
// too. Consider the following example:
//
//	func format(cond bool, s1, s2 string) []byte {
//	    var b []byte
//	    if cond {
//	        b = append(b, s1...) // stack=1: b grows to cap=64
//	    }
//	    b = append(b, s2...) // stack=2: b grows to 4096 if !cond, 128 otherwise
//	    return b
//	}
//
// If cond is true, b usually grows to cap=128 along the path
// `stack=1 -> stack=2`. If false, it grows to 4096 at `stack=2`, skipping
// `stack=1`. Computing optimal values per root stack is fine (128 for stack=1
// and 4096 for stack=2), but we should not grow the slice to a capacity of
// 4096 when following the `stack=1 -> stack=2` path. For that reason, the
// capacity on entry to growslice must be taken into account.
//
// growslice can be called at stack=2 in two ways:
//  1. oldCap == 64 means that we came from stack=1, i.e. cond is true.
//     Choose 128 as newCap.
//  2. oldCap == 0 means that cond is false and stack=1 was skipped.
//     Choose 4096 as newCap.
//
// To handle these cases, we pass two extra arguments to a specialized growslice:
//
// func growsliceSpecial(oldPtr unsafe.Pointer, newLen, oldCap, num int, et *_type, startCap, predCap int)
//
// For the `append` at stack=2, the following specialized growslice will be generated:
//
// b = growsliceSpecial(oldPtr, newLen, oldCap, num, et, 0, 4096)
//
// In other words, grow to 4096 when oldCap == 0, and behave as usual otherwise.
// On the `stack=1 -> stack=2` path, oldCap is 64 at `stack=2`, so the usual
// growslice implementation is used.
type globalChain struct {
	startCap int
	endCap   int
}

type allocInfo struct {
	numChains      int
	elemsPerChain  int // number of elements allocated per chain
	allocsPerChain int // number of allocations per chain
	totalElems     int // total elements allocated
	totalAllocs    int // total number of allocations
}

type trimmedStack struct {
	hash        stackHash
	frames      []*globalFrame
	chains      map[globalChain]*allocInfo
	lengths     map[uintptr]int
	totalChains int
	num         uint
	bestCand    candidateInfo
	stat        map[int][]globalChain
}

type candidateInfo struct {
	valid       bool
	startCap    int
	endCap      int
	deltaAllocs int
	deltaElems  int
}

// globalStat aggregates statistics for all strings, stacks, and frames seen
// across generations.
type globalStat struct {
	hashToString map[stringHash]string
	globalStacks map[stackHash]*globalStack
	globalFrames map[frameHash]*globalFrame
	depthStats   []depthStat
	table        io.Writer
	types        map[uint64]typeInfo
	profKind     profileKind
}

func (g *globalStat) addToGlobalFrame(gen *generation, f *frame) (*globalFrame, error) {
	// A trace can be cut between the stack dump and the string dump, in which
	// case the ids referenced by the frame were never defined. Fail instead of
	// emitting a frame with an empty function name.
	funchash, ok := gen.stringIdToHash[f.funcId]
	if !ok {
		return nil, fmt.Errorf("failed to add global frame: missing function string with id %d", f.funcId)
	}
	funcname, ok := g.hashToString[funchash]
	if !ok {
		return nil, fmt.Errorf("failed to add global frame: missing function name for string id %d", f.funcId)
	}
	filehash, ok := gen.stringIdToHash[f.fileId]
	if !ok {
		return nil, fmt.Errorf("failed to add global frame: missing file string with id %d", f.fileId)
	}
	framestr := funcname + ":" + f.line
	framehash := frameHash(hashString64(framestr))
	if fr, ok := g.globalFrames[framehash]; ok {
		return fr, nil
	}
	gf := &globalFrame{
		hash:     framehash,
		funcHash: funcHash(funchash),
		fileHash: filehash,
		line:     f.line,
		str:      framestr,
	}
	g.globalFrames[framehash] = gf
	return gf, nil
}

// allocsPerChain reports how many allocations the chain performed.
func (ch *chain) allocsPerChain() int {
	return len(ch.ptrs) - 1
}

// elemsPerChain reports the total number of elements allocated along the
// capacity chain. For example, the capacities 0 -> 2 -> 4 -> 8 allocate
// 2 + 4 + 8 = 14 elements.
func (ch *chain) elemsPerChain() (elems int) {
	for _, c := range ch.caps {
		elems += c
	}
	return
}

func isValidCapacity(n int) bool {
	return n == 0 || n > 0 && n&(n-1) == 0 || n%1024 == 0
}

func (m *mapInfo) allocsAndElemsPerChain(gs *globalStack) (allocs, elems int) {
	start := int(m.startCap)
	end := int(m.endCap)
	if start < 0 {
		panic(fmt.Sprintf("start < 0! start=%d\n", start))
	}
	if end < 0 {
		panic(fmt.Sprintf("end < 0! start=%d\n", start))
	}
	if start > end {
		panic(fmt.Sprintf("start > end! start=%d, end=%d\n", start, end))
	}
	if start == end {
		allocs = 0
		elems = 0
		return
	}
	if !isValidCapacity(start) {
		panic(fmt.Sprintf("start is not a valid capacity! start=%d\n", start))
	}
	if !isValidCapacity(end) {
		panic(fmt.Sprintf("end is not a valid capacity! end=%d\n", end))
	}
	if start <= 8 {
		elems = 8
	} else {
		elems = start
	}
	start = elems
	allocs++
	for {
		//fmt.Printf("elems=%d, end=%d, start=%d, end=%d\n", elems, end, start, end)
		gs.newCaps[start]++
		if start >= end {
			return
		}
		allocs++
		if start <= 1024 {
			start = start * 2
		} else {
			start += 1024
		}
		elems += start
	}
}

func (g *globalStat) addToGlobalStacks(gen *generation, st *stack) (*globalStack, error) {
	if len(st.frames) == 0 {
		// Some stacks do not have any frames for an unknown reason;
		// just skip them.
		return nil, nil
	}
	gframes := make([]*globalFrame, 0, len(st.frames))
	var b strings.Builder
	for _, fr := range st.frames {
		gf, err := g.addToGlobalFrame(gen, &fr)
		if err != nil {
			return nil, err
		}
		gframes = append(gframes, gf)
		b.WriteString(gf.str)
	}
	hash := hashString64(b.String())
	mergeChains := func(chains []chain, gchains map[globalChain]*allocInfo) error {
		for _, ch := range chains {
			if len(ch.ptrs) < 2 {
				return fmt.Errorf("failed to merge chain: not enough pointers")
			}
			allocsPerChain := ch.allocsPerChain()
			elemsPerChain := ch.elemsPerChain()
			gch := globalChain{startCap: ch.startCap, endCap: ch.endCap}
			allocinfo, ok := gchains[gch]
			if !ok {
				allocinfo = &allocInfo{allocsPerChain: allocsPerChain, elemsPerChain: elemsPerChain}
			}
			allocinfo.allocsPerChain = max(allocinfo.allocsPerChain, allocsPerChain)
			allocinfo.elemsPerChain = max(allocinfo.elemsPerChain, elemsPerChain)
			allocinfo.totalAllocs += allocsPerChain
			allocinfo.totalElems += elemsPerChain
			allocinfo.numChains++
			gchains[gch] = allocinfo
		}
		return nil
	}
	mergeMaps := func(s *stack, gs *globalStack) error {
		gmaps := gs.maps
		for _, info := range s.maps {
			typehash := typeHash(info.typehash)
			if _, ok := gmaps[typehash]; !ok {
				gmaps[typehash] = make(map[globalChain]*allocInfo)
			}
			chInfo := gmaps[typehash]
			if debug > 0 && info.endCap == 0 {
				printDebug("Map with id=%d is allocated but never grown\n", info.id)
			}
			gch := globalChain{startCap: int(info.startCap), endCap: int(info.endCap)}
			allocinfo, ok := chInfo[gch]
			allocsPerChain, elemsPerChain := info.allocsAndElemsPerChain(gs)
			if !ok {
				allocinfo = &allocInfo{allocsPerChain: allocsPerChain, elemsPerChain: elemsPerChain}
			}
			allocinfo.allocsPerChain = max(allocinfo.allocsPerChain, allocsPerChain)
			allocinfo.elemsPerChain = max(allocinfo.elemsPerChain, elemsPerChain)
			allocinfo.totalAllocs += allocsPerChain
			allocinfo.totalElems += elemsPerChain
			allocinfo.numChains++
			chInfo[gch] = allocinfo
			gs.chains[gch] = allocinfo
		}
		return nil
	}
	/*mergeLengths := func(s *stack, gs *globalStack) {
		for ln, num := range s.newCaps {
			gs.newCaps[int(ln)] += num
		}
	}*/
	stackHash := stackHash(hash)
	if gs, ok := g.globalStacks[stackHash]; ok {
		// We already have a corresponding global stack, so just update it.
		gs.num += st.num
		for ncap, num := range st.newCaps {
			gs.newCaps[ncap] += num
		}
		if err := mergeChains(st.chains, gs.chains); err != nil {
			return nil, err
		}
		if _, ok := gen.mapAllocStacks[st]; ok {
			mergeMaps(st, gs)
		}
		//mergeLengths(st, gs)
		return gs, nil
	}
	// Create a new globalStack.
	gchains := make(map[globalChain]*allocInfo)
	if err := mergeChains(st.chains, gchains); err != nil {
		return nil, err
	}
	gs := &globalStack{
		hash:    stackHash,
		frames:  gframes,
		num:     st.num,
		newCaps: st.newCaps,
		chains:  gchains,
		maps:    make(map[typeHash]map[globalChain]*allocInfo),
		//lengths: make(map[uintptr]int),
	}
	if _, ok := gen.mapAllocStacks[st]; ok {
		mergeMaps(st, gs)
	}
	//mergeLengths(st, gs)
	g.globalStacks[stackHash] = gs
	return gs, nil
}

// addGeneration adds a generation to the globalStat and updates its stack
// hashes.
func (g *globalStat) addGeneration(gen *generation) error {
	for _, st := range gen.stacks {
		gs, err := g.addToGlobalStacks(gen, st)
		if err != nil {
			return err
		}
		if gs == nil {
			continue
		}
		st.hash = gs.hash
	}
	return nil
}

// filterStacks drops stacks that are too rare to produce a reliable estimate.
// The trace must contain at least stackNumThreshold growslice samples in
// total, and a stack is kept only if it has at least that many samples of its
// own and has reached at least two distinct capacities. The threshold is
// deliberately conservative because a capacity derived from a handful of
// samples is more likely to hurt than help, and a stack's reliability depends
// on how often it was sampled rather than on its share of the trace.
func (g *globalStat) filterStacks() (ok bool, err error) {
	if len(g.globalStacks) == 0 {
		return false, nil
	}
	totalStacks := uint(0)
	for _, st := range g.globalStacks {
		totalStacks += st.num
	}
	const stackNumThreshold = 100
	if totalStacks < stackNumThreshold {
		// Too few stacks to analyze.
		return false, nil
	}
	for hash, stack := range g.globalStacks {
		if len(stack.frames) == 0 {
			return false, fmt.Errorf("global stack must contain at least one frame!")
		}
		// Exclude stacks that are rare or have fewer than two distinct
		// capacities.
		if stack.num < stackNumThreshold || (len(stack.newCaps) < 2 && g.profKind != profileMemmove) {
			delete(g.globalStacks, hash)
		}
	}
	return len(g.globalStacks) != 0, nil
}

// filterAndSortChains drops chains that are too rare to affect the estimate.
// A trimmed stack needs at least totalChainsThreshold chains. Chains are
// grouped by start capacity; a group must contain at least
// totalSubchainsThreshold of the stack's chains, and an individual chain must
// exceed chainWeightThreshold, so that a rare outlier cannot dominate the
// geometric mean.
func (st *trimmedStack) filterAndSortChains() bool {
	for _, ch := range st.chains {
		st.totalChains += ch.numChains
	}
	const totalChainsThreshold = 100
	if st.totalChains < totalChainsThreshold {
		if debugFindBest {
			printDebug("Stack %d: too few chains to analyze: %d (min=%d)\n", st.hash, st.totalChains, totalChainsThreshold)
		}
		return false
	}
	stat := make(map[int][]globalChain)
	for ch := range st.chains {
		stat[ch.startCap] = append(stat[ch.startCap], ch)
	}
	for start, chains := range stat {
		totalChains := 0
		for _, ch := range chains {
			totalChains += st.chains[ch].numChains
		}
		const totalSubchainsThreshold = 0.05
		ratio := float64(totalChains) / float64(st.totalChains)
		if ratio < totalSubchainsThreshold {
			if debugFindBest {
				printDebug("Stack %d (start cap=%d): too few chains to analyze (%.2f%%, min %.2f%%)\n",
					st.hash, start, ratio*100, totalSubchainsThreshold*100)
			}
			delete(stat, start)
		}
	}
	for idx, chains := range stat {
		slices.SortFunc(chains, func(x, y globalChain) int {
			if x.startCap != y.startCap {
				return x.startCap - y.startCap
			}
			return x.endCap - y.endCap
		})
		const chainWeightThreshold = 0.02
		j := 0
		for i := 0; i < len(chains); i++ {
			ch := chains[i]
			allocs := st.chains[ch]
			ratio := float64(allocs.numChains) / float64(st.totalChains)
			if ratio > chainWeightThreshold {
				chains[j] = ch
				j++
			} else {
				if debugFindBest {
					printDebug("Skip chain <start=%d, end=%d>: small weight (%.2f%%, min %.2f%%)\n",
						ch.startCap, ch.endCap, ratio*100, chainWeightThreshold*100)
				}
			}
		}
		if j == 0 {
			delete(stat, idx)
			continue
		}
		stat[idx] = chains[:j]
	}
	st.stat = stat
	return true
}

func (g *globalStat) trimStacks(depth uint) ([]*trimmedStack, error) {
	trimmedStacks := make(map[stackHash]*trimmedStack)
	for _, gs := range g.globalStacks {
		if len(gs.frames) < 1 {
			return nil, fmt.Errorf("global stack must contain at least one frame!")
		}
		var b strings.Builder
		length := min(uint(len(gs.frames)), depth+1)
		frames := gs.frames[:length]
		for _, fr := range frames {
			b.WriteString(fr.str)
		}
		hash := hashString64(b.String())
		stackHash := stackHash(hash)
		if _, ok := trimmedStacks[stackHash]; !ok {
			trimmedStacks[stackHash] = &trimmedStack{
				hash:    stackHash,
				chains:  make(map[globalChain]*allocInfo),
				frames:  frames,
				lengths: make(map[uintptr]int),
			}
		}
		trimmedStack := trimmedStacks[stackHash]
		trimmedStack.num += gs.num
		for ln, num := range gs.newCaps {
			trimmedStack.lengths[uintptr(ln)] += num
		}
		mergedChains := trimmedStack.chains
		for gc, gAllocs := range gs.chains {
			if _, ok := mergedChains[gc]; !ok {
				mergedChains[gc] = &allocInfo{}
			}
			allocs := mergedChains[gc]
			allocs.numChains += gAllocs.numChains
			allocs.totalElems += gAllocs.totalElems
			allocs.totalAllocs += gAllocs.totalAllocs
			allocs.allocsPerChain = max(allocs.allocsPerChain, gAllocs.allocsPerChain)
			allocs.elemsPerChain = max(allocs.elemsPerChain, gAllocs.elemsPerChain)
		}
	}
	if g.profKind != profileMemmove {
		for _, ts := range trimmedStacks {
			ok := ts.filterAndSortChains()
			if !ok || len(ts.stat) == 0 {
				delete(trimmedStacks, ts.hash)
			}
		}
	}
	if len(trimmedStacks) == 0 {
		return nil, nil
	}
	maxFrameLen := 0
	for _, st := range trimmedStacks {
		if len(st.frames) > maxFrameLen {
			maxFrameLen = len(st.frames)
		}
	}
	if depth+1 > uint(maxFrameLen) {
		// The requested depth is greater than the maximum available stack
		// depth. This means that depth+1 == uint(maxFrameLen) was already
		// covered, so there is no need to repeat it.
		return nil, nil
	}
	// Sort stacks by hash to make the profile deterministic.
	sorted := make([]*trimmedStack, 0, len(trimmedStacks))
	for _, st := range trimmedStacks {
		sorted = append(sorted, st)
	}
	slices.SortFunc(sorted, func(x, y *trimmedStack) int {
		if x.hash < y.hash {
			return -1
		} else if x.hash > y.hash {
			return 1
		}
		return 0
	})
	return sorted, nil
}

// findBestSolution finds the best capacity for each stack at the given depth
// and appends the result to g.depthStats. It reports whether any stack was
// added. Trimming keeps at least one frame per stack, but findBest drops stacks
// whose prediction would not be profitable, so a depth can still end up with no
// stacks. The caller stops at the first such depth, which keeps every emitted
// depth section non-empty.
func (g *globalStat) findBestSolution(depth uint) (bool, error) {
	trimmedStacks, err := g.trimStacks(depth)
	if err != nil {
		return false, err
	}
	if len(trimmedStacks) == 0 {
		return false, nil
	}
	if debug > 0 {
		printDebug("TRIMMED STACKS (depth=%d)\n", depth)
	}
	stat := depthStat{
		stacks: make([]profileStack, 0, len(trimmedStacks)),
	}
	for _, s := range trimmedStacks {
		if debug > 0 {
			g.printTrimmedStack(s)
		}
		if err = s.findBest(g.profKind); err != nil {
			return false, err
		}
		// No best candidate was found for this stack.
		if !s.bestCand.valid {
			continue
		}
		ps := profileStack{
			frames:       make([]profileFrame, 0, len(s.frames)),
			startCap:     s.bestCand.startCap,
			predictedCap: s.bestCand.endCap,
		}
		for _, fr := range s.frames {
			ps.frames = append(ps.frames, profileFrame{
				funchash: fr.funcHash,
				line:     fr.line,
			})
		}
		stat.stacks = append(stat.stacks, ps)
	}
	if len(stat.stacks) == 0 {
		return false, nil
	}
	// The depth is only useful if at least one stack has more context than
	// the previous depth. Stacks that carry the deeper context may have
	// been dropped by findBest as unprofitable, in which case this section
	// would just repeat the previous one, so stop here.
	maxFrames := 0
	for _, st := range stat.stacks {
		maxFrames = max(maxFrames, len(st.frames))
	}
	if maxFrames != int(depth)+1 {
		return false, nil
	}
	g.depthStats = append(g.depthStats, stat)
	if g.table != nil && depth == maxStackDepth {
		g.addStacksToTable(trimmedStacks)
	}
	return true, nil
}

func (s *trimmedStack) calculateProfit(chains []globalChain, bestIdx int) (deltaElems, deltaAllocs int) {
	newTotalAllocs := 0
	oldTotalAllocs := 0
	bestChain := chains[bestIdx]
	if bestChain.endCap == 0 {
		return
	}
	bestAllocs := s.chains[bestChain]
	expectedElems := 0
	actualElems := 0
	for i := 0; i <= bestIdx; i++ {
		ci := chains[i]
		ciAllocs := s.chains[ci]
		allocsPerChain := 1
		elemsPerChain := bestChain.endCap
		wastePerChain := bestChain.endCap - ciAllocs.elemsPerChain
		totalWaste := wastePerChain * ciAllocs.numChains
		deltaElems += totalWaste

		totalAllocs := allocsPerChain * ciAllocs.numChains
		totalElems := elemsPerChain * ciAllocs.numChains
		if debugFindBest {
			if bestIdx == i {
				printDebug("--->")
			} else {
				printDebug("    ")
			}
			perc := float64(ciAllocs.numChains) / float64(s.totalChains) * 100
			printDebug("End cap: %d: %d chains [%.2f%%] (allocs/chain=%d, elems/chain=%d, total_allocs=%d, total_elems=%d, waste/chain=%d, total_waste=%d)\n",
				ci.endCap, ciAllocs.numChains, perc, allocsPerChain, elemsPerChain, totalAllocs, totalElems, wastePerChain, totalWaste)
		}
		newTotalAllocs += totalAllocs
		oldTotalAllocs += ciAllocs.totalAllocs
		expectedElems += ciAllocs.numChains * ci.endCap
		actualElems += totalElems
	}

	for i := bestIdx + 1; i < len(chains); i++ {
		ci := chains[i]
		ciAllocs := s.chains[ci]
		allocsPerChain := ciAllocs.allocsPerChain - bestAllocs.allocsPerChain + 1
		elemsPerChain := ciAllocs.elemsPerChain - bestAllocs.elemsPerChain + bestChain.endCap
		totalElems := elemsPerChain * ciAllocs.numChains
		totalAllocs := allocsPerChain * ciAllocs.numChains
		if debugFindBest {
			perc := float64(ciAllocs.numChains) / float64(s.totalChains) * 100
			printDebug("    End cap: %d: %d chains [%.2f%%] (allocs/chain=%d, elems/chain=%d, total_allocs=%d, total_elems=%d)\n",
				ci.endCap, ciAllocs.numChains, perc, allocsPerChain, elemsPerChain, totalAllocs, totalElems)
		}
		deltaElems -= (ciAllocs.elemsPerChain - elemsPerChain) * ciAllocs.numChains
		newTotalAllocs += totalAllocs
		oldTotalAllocs += ciAllocs.totalAllocs
		expectedElems += ciAllocs.numChains * ci.endCap
		actualElems += ci.endCap * ciAllocs.numChains
	}
	deltaAllocs = newTotalAllocs - oldTotalAllocs
	if debugFindBest {
		printDebug("Delta elems: %d elements\nDelta allocs: %d\n", deltaElems, deltaAllocs)
		ratio := (float64(actualElems - expectedElems)) / float64(expectedElems) * 100
		printDebug("Expected/actual elems: %d/%d (%+.2f%%)\n", expectedElems, actualElems, ratio)
	}
	return
}

// findBest finds the best capacity for the trimmed stack.
//
// Consider the example:
//
//	func doAppend(a *[]int, n int) {
//	    for i := range n {
//	        *a = append(*a, i)
//	    }
//	}
//
// We get the following distribution of capacities (see the explanation of
// startCap and endCap above the globalChain type):
//
// total chain number = 1000
// startCap == 0 (70% chains):
//
//	endCap == 4: 350 chains (35%)
//	endCap == 64: 350 chains (35%)
//
// startCap == 8 (30% chains):
//
//	endCap == 256: 150 chains (15%)
//	endCap == 512: 150 chains (15%)
//
// To find the best {startCap, endCap} pair among all chains, we process the
// start capacities one at a time, pick the best candidate for each start
// capacity, and then choose the best of those candidates.
//
// We do the following steps:
//  1. Select startCap == 0.
//  2. Calculate the geomean for all end capacities. The geomean is 16 in our case.
//  3. Choose the closest endCap. It is 4. Save the pair {0, 4} as the best local
//     candidate. Calculate a potential profit for it (see below).
//  4. Find the best local candidate for startCap == 8.
//  5. Choose the best among the best local candidates.
//
// It takes 3 allocations to reach endCap == 4 from startCap == 0:
//
//	0 -> 1 -> 2 -> 4
//
// Total number of allocated elements per chain: 1 + 2 + 4 = 7. So:
//
//	allocs/chain = 3
//	elems/chain  = 7
//
// Preallocating capacity 4 gives the following improvement:
//
//	allocs/chain = 1
//	elems/chain  = 4
//
// endCap == 64 has the following initial values:
//
//	allocs/chain = 7
//	elems/chain  = 127
//
// Preallocating 4 elements gives:
//
//	allocs/chain = 5
//	elems/chain  = 124
//
// Before:
//
//	allocs_4     = allocs/chain(4) * num_chains(4) = 3 * 350 = 1050
//	elems_4      = elems/chain(4) * num_chains(4) = 7 * 350 = 2450
//	allocs_64    = 7 * 350 = 2450
//	elems_64     = 127 * 350 = 44450
//	total_allocs = 1050 + 2450 = 3500
//	total_elems  = 2450 + 44450 = 46900
//
// After:
//
//	allocs_4     = 1 * 350 = 350
//	elems_4      = 4 * 350 = 1400
//	allocs_64    = 5 * 350 = 1750
//	elems_64     = 124 * 350 = 43400
//	total_allocs = 350 + 1750 = 2100
//	total_elems  = 1400 + 43400 = 44800
//
// Total:
//
//	deltaAllocs = -1400
//	deltaElems  = 44800 - 46900 = -2100
//
//	candidate_0 = {startCap: 0, endCap: 4, deltaAllocs: -1400, deltaElems: -2100}
//
// For startCap == 8, the result is the following (geomean=362):
//
//	candidate_8 = {startCap: 8, endCap: 256, deltaAllocs: -1200, deltaElems: -72000}
//
// When choosing the best candidate, we use the following criteria to save
// memory:
// 1. Select the candidate with the smallest deltaElems.
// 2. If tied, choose the candidate with the smallest deltaAllocs.
//
// In our case, candidate_8 is the best one.
func (s *trimmedStack) findBest(kind profileKind) error {
	if kind == profileMemmove {
		return s.findBestForMemmove()
	}
	totalChains := s.totalChains
	if debugFindBest {
		strs := make([]string, 0, len(s.frames))
		for _, fr := range s.frames {
			strs = append(strs, fr.str)
		}
		printDebug("FIND BEST: check stack %d (num=%d, chains=%d) [%s]\n", s.hash, s.num, totalChains, strings.Join(strs, "|"))
	}
	candidates := make([]candidateInfo, 0, len(s.stat))
	for startCap, chains := range s.stat {
		if debugFindBest {
			printDebug("=== Start cap: %d ===\n", startCap)
		}
		oneAllocPerChain := 0
		for _, ch := range chains {
			if allocs, ok := s.chains[ch]; ok && allocs.allocsPerChain == 1 {
				oneAllocPerChain++
			}
		}
		// Some slices call growslice only once, so their final capacity is set
		// by the first allocation. If a single allocation can reach several
		// different final capacities, skip that case to keep the estimate
		// simple.
		if oneAllocPerChain > 1 {
			if debugFindBest {
				printDebug("SKIP: has %d allocs/chain == 1\n", oneAllocPerChain)
			}
			continue
		}

		numChainsForStart := 0
		for _, ch := range chains {
			numChainsForStart += s.chains[ch].numChains
		}
		avg := float64(0)
		geomean := float64(1)
		for _, ch := range chains {
			numchains := float64(s.chains[ch].numChains)
			geomean *= math.Pow(float64(ch.endCap), numchains/float64(numChainsForStart))
			avg += float64(ch.endCap) * numchains / float64(numChainsForStart)
		}
		if debugFindBest {
			printDebug("GEOMEAN=%.3f, AVG=%.3f\n", geomean, avg)
		}
		if geomean == 0 {
			geomean = avg
		}
		bestIdx := 0
		for i := 0; i < len(chains)-1; i++ {
			endLeft := float64(chains[i].endCap)
			endRight := float64(chains[i+1].endCap)
			if endLeft <= geomean && geomean < endRight {
				distLeft := geomean - endLeft
				distRight := endRight - geomean
				if distLeft <= distRight {
					bestIdx = i
				} else {
					bestIdx = i + 1
				}
				break
			}
		}

		deltaElems, deltaAllocs := s.calculateProfit(chains, bestIdx)
		for deltaElems >= 0 && bestIdx > 0 {
			bestIdx--
			deltaElems, deltaAllocs = s.calculateProfit(chains, bestIdx)
		}
		if deltaElems >= 0 {
			continue
		}
		bestCand := candidateInfo{
			startCap:    chains[bestIdx].startCap,
			endCap:      chains[bestIdx].endCap,
			deltaElems:  deltaElems,
			deltaAllocs: deltaAllocs,
		}
		candidates = append(candidates, bestCand)
	}
	if len(candidates) == 0 {
		return nil
	}
	slices.SortFunc(candidates, func(x, y candidateInfo) int {
		if x.deltaElems != y.deltaElems {
			return x.deltaElems - y.deltaElems
		}
		if x.deltaAllocs != y.deltaAllocs {
			return x.deltaAllocs - y.deltaAllocs
		}
		return x.startCap - y.startCap
	})
	totalBestCand := candidates[0]
	totalBestCand.valid = true
	if debugFindBest {
		printDebug("FOUND BEST CHAIN (depth=%d): start_size=%d, end_size=%d, delta_allocs=%d, delta_elems=%d\n",
			len(s.frames), totalBestCand.startCap, totalBestCand.endCap, totalBestCand.deltaAllocs, totalBestCand.deltaElems)
	}
	s.bestCand = totalBestCand
	return nil
}

func (s *trimmedStack) findBestForMemmove() error {
	totalChains := s.totalChains
	if debugFindBest {
		strs := make([]string, 0, len(s.frames))
		for _, fr := range s.frames {
			strs = append(strs, fr.str)
		}
		printDebug("FIND BEST: check stack %d (num=%d, chains=%d) [%s]\n", s.hash, s.num, totalChains, strings.Join(strs, "|"))
	}
	type pair struct {
		size      uintptr
		freq      int
		callCost  int
		totalCost int
	}
	list := make([]pair, 0, len(s.lengths))
	for ln, num := range s.lengths {
		callCost := memmoveCallCostArm64(ln)
		list = append(list, pair{ln, num, callCost, 0})
	}
	slices.SortFunc(list, func(x, y pair) int {
		if y.freq != x.freq {
			return y.freq - x.freq
		}
		if y.size > x.size {
			return 1
		}
		return -1
	})

	basicCost := 0
	for i := 0; i < len(list); i++ {
		basicCost += list[i].callCost * list[i].freq
		const lengthCheckCost = 1
		costOthers := 0
		for j := 0; j < len(list); j++ {
			if i == j {
				continue
			}
			pj := list[j]
			costOthers += (lengthCheckCost + pj.callCost) * pj.freq
		}
		costSelf := lengthCheckCost * list[i].freq
		totalCost := costOthers + costSelf
		list[i].totalCost = totalCost
	}
	validCosts := make([]pair, 0)
	for _, p := range list {
		if p.totalCost >= basicCost {
			continue
		}
		validCosts = append(validCosts, p)
	}
	slices.SortFunc(validCosts, func(x, y pair) int {
		return x.totalCost - y.totalCost
	})

	if debugFindBest {
		printDebug("Rating (size -> freq), basic_cost=%d:\n", basicCost)
		for _, p := range list {
			printDebug("%d -> %d (one_call_cost=%d, total_cost=%d)\n", p.size, p.freq, p.callCost, p.totalCost)
		}
	}
	if len(validCosts) == 0 {
		if debugFindBest {
			printDebug("COULDN'T FIND BEST LENGTH\n")
		}
		return nil
	}
	if len(validCosts) == 1 {
		best := validCosts[0]
		s.bestCand = candidateInfo{valid: true, startCap: 0, endCap: int(best.size)}
		if debugFindBest {
			printDebug("FOUND BEST LENGTH (depth=%d): length=%d (freq=%d)\n",
				len(s.frames), best.size, best.freq)
		}
		return nil
	}
	best0 := validCosts[0]
	best1 := validCosts[1]
	ratio := float64(best0.totalCost) / float64(best1.totalCost)
	const maxRatio = 0.8
	if ratio > maxRatio {
		if debugFindBest {
			printDebug("COULDN'T FIND BEST LENGTH: ratio=%.2f is too high (max=%.2f)\n", ratio, maxRatio)
		}
		return nil
	}
	best := best0
	if debugFindBest {
		printDebug("FOUND BEST LENGTH (depth=%d): length=%d (freq=%d)\n",
			len(s.frames), best.size, best.freq)
	}
	s.bestCand = candidateInfo{valid: true, startCap: 0, endCap: int(best.size)}
	return nil
}
