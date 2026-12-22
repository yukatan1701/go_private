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

type stack struct {
	id     uint64
	frames []frame
	num    uint // number of times the stack appeared in the trace
	hash   stackHash
}

type typeHash uint32

type typeAllocInfo struct {
	hash           typeHash
	totalObjNumber int
	slices         struct {
		slotSizes map[int]int
		userSizes map[int]int
		stacks    map[*stack]int
	}
	objects struct {
		slotSizes map[int]int
		userSizes map[int]int
		stacks    map[*stack]int
	}
}

type generation struct {
	id             int
	stacks         map[uint64]*stack // stackId -> *stack
	stringIdToHash map[int]stringHash
	types          map[typeHash]*typeAllocInfo
}

func newStack(id uint64) *stack {
	return &stack{
		id:     id,
		frames: make([]frame, 0),
	}
}

func newGeneration(id int) *generation {
	return &generation{
		id:             id,
		stacks:         make(map[uint64]*stack),
		stringIdToHash: make(map[int]stringHash),
		types:          make(map[typeHash]*typeAllocInfo),
	}
}

const parsingErrPrefix string = "failed to parse extra event"

func (gen *generation) readTypeAllocObject(ev *raw.Event) error {
	if ev.Ev != go122.EvTypeAllocObject {
		return fmt.Errorf("%s: invalid event: got %d, want %d", parsingErrPrefix, ev.Ev, go122.EvTypeAllocObject)
	}
	// Args: dt (skipped), typeHash, isSlice, size, userSize, stackId
	spec := ev.Version.Specs()[ev.Ev]
	argNum := len(spec.Args)
	if len(ev.Args) != argNum {
		return fmt.Errorf("%s: invalid number of args: got %d, want %d", parsingErrPrefix, len(ev.Args), argNum)
	}
	hash := typeHash(ev.Args[1])
	isSlice := ev.Args[2] > 0
	size := int(ev.Args[3])
	userSize := int(ev.Args[4])
	stackId := ev.Args[5]
	if _, ok := gen.stacks[stackId]; !ok {
		gen.stacks[stackId] = newStack(stackId)
	}
	stck := gen.stacks[stackId]
	stck.num++
	if _, ok := gen.types[hash]; !ok {
		typ := &typeAllocInfo{
			hash: hash,
		}
		typ.slices.slotSizes = make(map[int]int)
		typ.slices.userSizes = make(map[int]int)
		typ.slices.stacks = make(map[*stack]int)
		typ.objects.slotSizes = make(map[int]int)
		typ.objects.userSizes = make(map[int]int)
		typ.objects.stacks = make(map[*stack]int)
		gen.types[hash] = typ
	}
	typ := gen.types[hash]
	if isSlice {
		typ.slices.slotSizes[size]++
		typ.slices.userSizes[userSize]++
		typ.slices.stacks[stck]++
	} else {
		typ.objects.slotSizes[size]++
		typ.objects.userSizes[userSize]++
		typ.objects.stacks[stck]++
	}
	typ.totalObjNumber++
	return nil
}

func (gen *generation) readStack(ev *raw.Event, depthLimit int) error {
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
	useDepthLimit := depthLimit > 0
	for i := 0; i < len(frames) && (!useDepthLimit || depth <= depthLimit); i += 4 {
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
