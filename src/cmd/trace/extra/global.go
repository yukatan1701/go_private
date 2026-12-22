// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package extra

import (
	"fmt"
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
	hash   stackHash
	frames []*globalFrame
	num    uint
}

type globalFrame struct {
	hash     frameHash
	funcHash funcHash
	fileHash stringHash
	line     string
	str      string
}

type globalTypeAllocInfo struct {
	hash           typeHash
	totalObjNumber int
	slices         struct {
		slotSizes map[int]int
		userSizes map[int]int
		stacks    map[*globalStack]int
	}
	objects struct {
		slotSizes map[int]int
		userSizes map[int]int
		stacks    map[*globalStack]int
	}
}

// globalStat aggregates statistics for all strings, stacks, and frames seen
// across generations.
type globalStat struct {
	hashToString map[stringHash]string
	globalStacks map[stackHash]*globalStack
	globalFrames map[frameHash]*globalFrame
	types        map[typeHash]*globalTypeAllocInfo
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
	stackHash := stackHash(hash)
	if gs, ok := g.globalStacks[stackHash]; ok {
		// We already have a corresponding global stack, so just update it.
		gs.num += st.num
		return gs, nil
	}
	// Create a new globalStack.
	gs := &globalStack{
		hash:   stackHash,
		frames: gframes,
		num:    st.num,
	}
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
	for _, typ := range gen.types {
		if _, ok := g.types[typ.hash]; !ok {
			gtyp := &globalTypeAllocInfo{hash: typ.hash}
			gtyp.slices.slotSizes = make(map[int]int)
			gtyp.slices.userSizes = make(map[int]int)
			gtyp.slices.stacks = make(map[*globalStack]int)
			gtyp.objects.slotSizes = make(map[int]int)
			gtyp.objects.userSizes = make(map[int]int)
			gtyp.objects.stacks = make(map[*globalStack]int)
			g.types[typ.hash] = gtyp
		}
		gtyp := g.types[typ.hash]
		gtyp.totalObjNumber += typ.totalObjNumber
		// Keep size counts even when a truncated trace omits stack records.
		// slices
		for size, num := range typ.slices.slotSizes {
			gtyp.slices.slotSizes[size] += num
		}
		for size, num := range typ.slices.userSizes {
			gtyp.slices.userSizes[size] += num
		}
		for st, num := range typ.slices.stacks {
			if len(st.frames) == 0 {
				continue
			}
			gst, ok := g.globalStacks[st.hash]
			if !ok {
				return fmt.Errorf("No generation stack (hash=%v) in global stacks", st.hash)
			}
			gtyp.slices.stacks[gst] += num
		}

		// regular objects
		for size, num := range typ.objects.slotSizes {
			gtyp.objects.slotSizes[size] += num
		}
		for size, num := range typ.objects.userSizes {
			gtyp.objects.userSizes[size] += num
		}
		for st, num := range typ.objects.stacks {
			if len(st.frames) == 0 {
				continue
			}
			gst, ok := g.globalStacks[st.hash]
			if !ok {
				return fmt.Errorf("No generation stack (hash=%v) in global stacks", st.hash)
			}
			gtyp.objects.stacks[gst] += num
		}
	}
	return nil
}
