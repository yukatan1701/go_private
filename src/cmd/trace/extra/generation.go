// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package extra

import (
	"fmt"
	"hash/fnv"
	"internal/trace/event/go122"
	"internal/trace/raw"
	"strconv"
)

type (
	stringHash uint64
	stackHash  stringHash
	frameHash  stringHash
	funcHash   stringHash
)

func hashString64(s string) stringHash {
	h := fnv.New64a()
	// Write never returns an error.
	h.Write([]byte(s))
	return stringHash(h.Sum64())
}

type frame struct {
	funcId int
	fileId int
	// The line is only ever used as a string, so there is no need to convert
	// it to an integer.
	line string
}

// A chain is the sequence of pointers and capacities observed for one slice
// as it grows.
type chain struct {
	ptrs     []uintptr
	caps     []int
	startCap int
	endCap   int
	stackSeq []uint64 // stack IDs along this chain
}

type typeHash uint32

type stack struct {
	id           uint64
	frames       []frame
	newCaps      map[int]int // number of times each new capacity occurred
	num          uint        // number of times the stack appeared in the trace
	hash         stackHash
	chains       []chain
	maps         map[uint64]*mapInfo
	intermediate bool
}

type chainInfo struct {
	rootStack *stack
	chainIdx  int // index of this chain in rootStack.chains
	lastCap   int
}

type generation struct {
	id             int
	stacks         map[uint64]*stack // stackId -> *stack
	stringIdToHash map[int]stringHash

	// Each root stack holds the pointer chains that start at the call site it
	// represents.
	//
	// chain1 (stack=1):  ptr1 -> ptr2 -> ptr3
	// chain2 (stack=2):  ptr4 -> ptr5
	//
	// When a new {oldPtr, newPtr} pair arrives, we need to determine which
	// chain it belongs to. lastPtrToChain maps the last pointer of each chain
	// to the chain's root stack, so oldPtr identifies the chain.
	lastPtrToChain map[uintptr]chainInfo
	maps           map[uint64]*mapInfo
	mapAllocStacks map[*stack]struct{}
	//mapIdToRootStack map[uint64]*stack
}

type traceMapKind uint8

const (
	traceMapUnknown traceMapKind = iota
	traceMap32
	traceMap32ptr
	traceMap64
	traceMap64ptr
	traceMapString
	traceMapGeneric
)

type mapExtraInfo struct {
	// stack -> has growth
	writeStacks map[*stack]bool
	readStacks  map[*stack]bool
	read1       int
	read2       int
	//maxUsed     int
}

type mapInfo struct {
	id        uint64
	assignNum uint64
	typehash  typeHash
	// key -> value
	keys       map[uintptr]uint64
	kind       traceMapKind
	hint       uint64
	startCap   uint64
	endCap     uint64
	length     uint64
	allocStack *stack
	extra      mapExtraInfo
}

type globalMap struct {
	hasMakemap bool
	assignNums map[uint64]int
	typehash   typeHash
	// key -> value
	keys       map[uintptr]uint64
	kind       traceMapKind
	lengths    map[uint64]int
	capacities map[uint64]int
}

func newStack(id uint64) *stack {
	return &stack{
		id:      id,
		frames:  make([]frame, 0),
		newCaps: make(map[int]int),
		chains:  make([]chain, 0),
		maps:    make(map[uint64]*mapInfo),
	}
}

func newGeneration(id int) *generation {
	return &generation{
		id:             id,
		stacks:         make(map[uint64]*stack),
		stringIdToHash: make(map[int]stringHash),
		lastPtrToChain: make(map[uintptr]chainInfo),
		maps:           make(map[uint64]*mapInfo),
		mapAllocStacks: make(map[*stack]struct{}),
	}
}

const parsingErrPrefix string = "failed to parse extra event"

func (gen *generation) readGrowslice(ev *raw.Event) error {
	if ev.Ev != go122.EvGrowslice {
		return fmt.Errorf("%s: invalid event: got %d, want %d", parsingErrPrefix, ev.Ev, go122.EvGrowslice)
	}
	// Args: dt (skipped), oldPtr, newPtr, oldCap, newCap, stackId
	spec := ev.Version.Specs()[ev.Ev]
	argNum := len(spec.Args)
	if len(ev.Args) != argNum {
		return fmt.Errorf("%s: invalid number of args: got %d, want %d", parsingErrPrefix, len(ev.Args), argNum)
	}
	oldPtr := uintptr(ev.Args[1])
	newPtr := uintptr(ev.Args[2])
	oldCap := int(ev.Args[3])
	newCap := int(ev.Args[4])
	stackId := ev.Args[5]
	if _, ok := gen.stacks[stackId]; !ok {
		gen.stacks[stackId] = newStack(stackId)
	}
	stack := gen.stacks[stackId]
	stack.num++
	chainPos, ok := gen.lastPtrToChain[oldPtr]
	if !ok || chainPos.lastCap != oldCap {
		// The current generation has no such chain yet, so start a new one.
		// The current stack becomes a root stack.
		idx := len(stack.chains)
		stack.chains = append(stack.chains, chain{
			ptrs:     append([]uintptr{}, oldPtr, newPtr),
			caps:     append([]int{}, newCap),
			startCap: oldCap,
			endCap:   newCap,
			stackSeq: append([]uint64{}, stackId),
		})
		gen.lastPtrToChain[newPtr] = chainInfo{
			rootStack: stack,
			chainIdx:  idx,
			lastCap:   newCap,
		}
		stack.newCaps[newCap]++
		return nil
	}
	rootStack := chainPos.rootStack
	chain := &rootStack.chains[chainPos.chainIdx]
	if len(chain.ptrs) < 2 {
		return fmt.Errorf("%s: too few pointers in a chain: got %d, want >= 2", parsingErrPrefix, len(chain.ptrs))
	}
	if len(chain.stackSeq) == 0 {
		return fmt.Errorf("%s: no stack sequence for a non-empty chain", parsingErrPrefix)
	}
	chain.ptrs = append(chain.ptrs, newPtr)
	chain.caps = append(chain.caps, newCap)
	chain.endCap = newCap
	rootStack.newCaps[newCap]++
	if stack != rootStack {
		lastStackId := chain.stackSeq[len(chain.stackSeq)-1]
		if lastStackId != stackId {
			chain.stackSeq = append(chain.stackSeq, stackId)
		}
		stack.intermediate = true
	}
	delete(gen.lastPtrToChain, oldPtr)
	gen.lastPtrToChain[newPtr] = chainInfo{
		rootStack: rootStack,
		chainIdx:  chainPos.chainIdx,
		lastCap:   newCap,
	}
	return nil
}

func (gen *generation) readStack(ev *raw.Event) error {
	if ev.Ev != go122.EvStack {
		return fmt.Errorf("%s: invalid event: got %d, want %d", parsingErrPrefix, ev.Ev, go122.EvStack)
	}
	spec := ev.Version.Specs()[ev.Ev]
	if !spec.IsStack {
		return fmt.Errorf("%s: invalid event type: expected a stack event", parsingErrPrefix)
	}
	id := ev.Args[0]
	stack, ok := gen.stacks[id]
	if !ok {
		// This stack never appeared in a Growslice event, so skip it.
		return nil
	}
	frames := ev.Args[len(spec.Args):]
	depth := 0
	for i := 0; i < len(frames) && depth <= maxStackDepth; i += 4 {
		funcId := frames[i+1]
		fileId := frames[i+2]
		line := strconv.Itoa(int(frames[i+3]))
		stack.frames = append(stack.frames, frame{funcId: int(funcId), fileId: int(fileId), line: line})
		depth++
	}
	return nil
}

func (gen *generation) readString(ev *raw.Event, gs *globalStat) error {
	if ev.Ev != go122.EvString {
		return fmt.Errorf("%s: invalid event: got %d, want %d", parsingErrPrefix, ev.Ev, go122.EvString)
	}
	if ev.Data == nil {
		return fmt.Errorf("%s: nil data for EvString", parsingErrPrefix)
	}
	id := int(ev.Args[0])
	datastr := string(ev.Data)
	hash := hashString64(datastr)
	gen.stringIdToHash[id] = hash
	if str, ok := gs.hashToString[hash]; ok && str != datastr {
		return fmt.Errorf("%s: string mismatch for the same id=%d: got %s, want %s", parsingErrPrefix, id, str, datastr)
	} else if !ok {
		gs.hashToString[hash] = datastr
	}
	return nil
}

// canMerge reports whether every frame of the generation can be resolved with
// the strings read so far. A trace can be cut in the middle of the stack or
// string table, in which case the generation is incomplete and must be
// discarded rather than merged with missing function or file names.
func (gen *generation) canMerge() bool {
	for _, st := range gen.stacks {
		for _, fr := range st.frames {
			if _, ok := gen.stringIdToHash[fr.funcId]; !ok {
				return false
			}
			if _, ok := gen.stringIdToHash[fr.fileId]; !ok {
				return false
			}
		}
	}
	return true
}

func (gen *generation) readMapAssign(ev *raw.Event) error {
	if ev.Ev != go122.EvMapAssign {
		return fmt.Errorf("%s: invalid event: got %d, want %d", parsingErrPrefix, ev.Ev, go122.EvMapAssign)
	}
	// Args: dt (skipped), id, typehash, key, value, length, kind, stackId
	spec := ev.Version.Specs()[ev.Ev]
	argNum := len(spec.Args)
	if len(ev.Args) != argNum {
		return fmt.Errorf("%s: invalid number of args: got %d, want %d", parsingErrPrefix, len(ev.Args), argNum)
	}
	id := ev.Args[1]
	typehash := typeHash(ev.Args[2])
	key := uintptr(ev.Args[3])
	value := uint64(ev.Args[4])
	length := uint64(ev.Args[5])
	kind := traceMapKind(ev.Args[6])
	stackId := ev.Args[7]
	if _, ok := gen.stacks[stackId]; !ok {
		gen.stacks[stackId] = newStack(stackId)
	}
	stck := gen.stacks[stackId]
	stck.num++
	var info *mapInfo
	var ok bool
	if info, ok = gen.maps[id]; !ok {
		info = &mapInfo{
			id:       id,
			typehash: typehash,
			kind:     traceMapUnknown,
			keys:     make(map[uintptr]uint64),
			hint:     0, // ???
			startCap: 0, // TODO: ???
			endCap:   0,
			extra: mapExtraInfo{
				writeStacks: make(map[*stack]bool),
				readStacks:  make(map[*stack]bool),
			},
		}
		gen.maps[id] = info
	}

	info.typehash = typehash
	info.assignNum++
	info.kind = kind
	info.length = max(info.length, length)
	info.keys[key] = value
	if _, ok := info.extra.writeStacks[stck]; !ok {
		info.extra.writeStacks[stck] = false
	}
	return nil
}

func (gen *generation) readMapAccess(ev *raw.Event) error {
	if ev.Ev != go122.EvMapAccess {
		return fmt.Errorf("%s: invalid event: got %d, want %d", parsingErrPrefix, ev.Ev, go122.EvMapAccess)
	}
	// Args: dt (skipped), id, typehash, key, is2, length, kind, stackId
	spec := ev.Version.Specs()[ev.Ev]
	argNum := len(spec.Args)
	if len(ev.Args) != argNum {
		return fmt.Errorf("%s: invalid number of args: got %d, want %d", parsingErrPrefix, len(ev.Args), argNum)
	}
	id := ev.Args[1]
	typehash := typeHash(ev.Args[2])
	// key := uintptr(ev.Args[3])
	is2 := ev.Args[4] > 0
	length := uint64(ev.Args[5])
	kind := traceMapKind(ev.Args[6])
	stackId := ev.Args[7]
	if _, ok := gen.stacks[stackId]; !ok {
		gen.stacks[stackId] = newStack(stackId)
	}
	stck := gen.stacks[stackId]
	stck.num++
	var info *mapInfo
	var ok bool
	if info, ok = gen.maps[id]; !ok {
		info = &mapInfo{
			id:       id,
			typehash: typehash,
			kind:     traceMapUnknown,
			keys:     make(map[uintptr]uint64),
			hint:     0, // ???
			startCap: 0, // TODO: ???
			endCap:   0,
			extra: mapExtraInfo{
				writeStacks: make(map[*stack]bool),
				readStacks:  make(map[*stack]bool),
			},
		}
		gen.maps[id] = info
	}

	info.typehash = typehash
	info.kind = kind
	info.length = max(info.length, length)
	if is2 {
		info.extra.read2++
	} else {
		info.extra.read1++
	}
	//info.keys[key] = value
	if _, ok := info.extra.readStacks[stck]; !ok {
		info.extra.readStacks[stck] = true
	}
	return nil
}

func (gen *generation) readGrowMap(ev *raw.Event) error {
	if ev.Ev != go122.EvGrowMap {
		return fmt.Errorf("%s: invalid event: got %d, want %d", parsingErrPrefix, ev.Ev, go122.EvGrowMap)
	}
	// Args: dt (skipped), id, typehash, used, cap, stackId
	spec := ev.Version.Specs()[ev.Ev]
	argNum := len(spec.Args)
	if len(ev.Args) != argNum {
		return fmt.Errorf("%s: invalid number of args: got %d, want %d", parsingErrPrefix, len(ev.Args), argNum)
	}
	id := ev.Args[1]
	typehash := typeHash(ev.Args[2])
	//used := int(ev.Args[3])
	capacity := uint64(ev.Args[4])
	stackId := ev.Args[5]
	if _, ok := gen.stacks[stackId]; !ok {
		gen.stacks[stackId] = newStack(stackId)
	}
	stck := gen.stacks[stackId]
	stck.num++
	var info *mapInfo
	var ok bool
	if info, ok = gen.maps[id]; !ok {
		info = &mapInfo{
			id:       id,
			typehash: typehash,
			kind:     traceMapUnknown,
			keys:     make(map[uintptr]uint64),
			startCap: capacity,
			endCap:   capacity,
			extra: mapExtraInfo{
				writeStacks: make(map[*stack]bool),
				readStacks:  make(map[*stack]bool),
			},
		}
		gen.maps[id] = info
	}
	info.endCap = max(info.endCap, capacity)
	info.extra.writeStacks[stck] = true
	//gen.maps[id].newCaps[int(capacity)]++
	return nil
}

func (gen *generation) readNewMap(ev *raw.Event) error {
	if ev.Ev != go122.EvNewMap {
		return fmt.Errorf("%s: invalid event: got %d, want %d", parsingErrPrefix, ev.Ev, go122.EvNewMap)
	}
	// Args: dt (skipped), id, typehash, hint, capacity, stackId
	spec := ev.Version.Specs()[ev.Ev]
	argNum := len(spec.Args)
	if len(ev.Args) != argNum {
		return fmt.Errorf("%s: invalid number of args: got %d, want %d", parsingErrPrefix, len(ev.Args), argNum)
	}
	id := uint64(ev.Args[1])
	typehash := typeHash(ev.Args[2])
	hint := uint64(ev.Args[3])
	capacity := ev.Args[4]
	stackId := ev.Args[5]
	if _, ok := gen.stacks[stackId]; !ok {
		gen.stacks[stackId] = newStack(stackId)
	}
	stck := gen.stacks[stackId]
	stck.num++
	var info *mapInfo
	if mp, ok := gen.maps[id]; ok {
		info = mp
		info.hint = hint
		info.startCap = min(info.startCap, capacity)
		info.endCap = max(info.endCap, capacity)
	} else {
		info = &mapInfo{
			id:       id,
			typehash: typehash,
			kind:     traceMapUnknown,
			keys:     make(map[uintptr]uint64),
			hint:     hint,
			startCap: 0,
			endCap:   capacity,
			extra: mapExtraInfo{
				writeStacks: make(map[*stack]bool),
				readStacks:  make(map[*stack]bool),
			},
		}
		gen.maps[id] = info
	}
	info.allocStack = stck
	gen.mapAllocStacks[stck] = struct{}{}
	stck.maps[id] = info
	//stack.newCaps[int(capacity)]++
	return nil
}
