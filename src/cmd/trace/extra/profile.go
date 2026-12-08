// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package extra

import (
	"bytes"
	"fmt"
	"io"
	"slices"
)

// Depth of a context-sensitive profile. Consider this call stack:
//
// func1      // 'append' here
// func2:20
// func3:30
//
// A trace does not record inlined call sites, so we compute an optimal slice
// capacity for each supported call stack depth. For example:
//
// depth == 0: compute a capacity for each stack with 'func1' as the top frame.
// depth == 1: compute a capacity for each stack with 'func1|func2:20' as the top two frames.
// depth >= 2: likewise.
//
// The profile stores a contiguous prefix of depths starting at depth 0 and
// stops at the first depth without statistics. Trimming always keeps at least
// one frame per stack, but findBest may discard every stack at a depth as
// unprofitable, so stopping there keeps every emitted depth section non-empty.
// When generating a call to the specialized growslice, the compiler checks the
// inlining depth and looks for the matching information in the profile.
//
// The depth is currently fixed at 1, though other values are supported.
// TODO: take this value from a 'go tool trace' argument?
const maxStackDepth = 1

// Call stack information for each supported depth.
type depthStat struct {
	stacks []profileStack
}

type profileFrame struct {
	funchash funcHash
	line     string
}

type profileStack struct {
	frames       []profileFrame
	startCap     int
	predictedCap int
}

const sliceHeader = "EXTRA SLICE PROFILE V1\n"
const mapHeader = "EXTRA MAP PROFILE V1\n"
const memmoveHeader = "EXTRA MEMMOVE PROFILE V1\n"

type profileKind uint8

const (
	profileSlice profileKind = iota
	profileMap
	profileMemmove
)

// Emit an empty profile with the following structure (func_number == -1):
//
//	header
//	-1
func (g *globalStat) emitEmptyProfile(w io.Writer) error {
	var b bytes.Buffer
	var header string
	switch g.profKind {
	case profileSlice:
		header = sliceHeader
	case profileMap:
		header = mapHeader
	case profileMemmove:
		header = memmoveHeader
	default:
		return fmt.Errorf("unknown profile kind: %v", g.profKind)
	}
	b.WriteString(header)
	fmt.Fprintln(&b, "-1")
	_, err := w.Write(b.Bytes())
	return err
}

// The slice profile has the following structure:
//
//	header
//	func_number
//	func_id_1 func_name_1
//	func_id_2 func_name_2
//	...
//	func_id_n func_name_n
//	max_depth
//	stack_num_for_depth_0
//	frame_num_0 func_id_x line_x start_cap predicted_cap
//	frame_num_1 ...
//	...
//	stack_num_for_depth_1
//	frame_num_0 func_id_x line_x func_id_y line_y start_cap predicted_cap
//	frame_num_1 ...
//	...
//
// If func_number == -1, the profile is considered empty.
func (g *globalStat) emitProfile(w io.Writer) error {
	if len(g.depthStats) == 0 {
		return g.emitEmptyProfile(w)
	}

	var b bytes.Buffer
	var header string
	switch g.profKind {
	case profileSlice:
		header = sliceHeader
	case profileMap:
		header = mapHeader
	case profileMemmove:
		header = memmoveHeader
	default:
		return fmt.Errorf("unknown profile kind: %v", g.profKind)
	}
	b.WriteString(header)

	allHashes := make(map[funcHash]int)
	for _, ds := range g.depthStats {
		for _, st := range ds.stacks {
			for _, fr := range st.frames {
				allHashes[fr.funchash] = -1
			}
		}
	}
	hashes := make([]funcHash, 0, len(allHashes))
	for hash := range allHashes {
		hashes = append(hashes, hash)
	}
	// Sort the function hashes and assign a profile index to each.
	slices.Sort(hashes)
	for i, hash := range hashes {
		allHashes[hash] = i
	}

	funcNumber := len(hashes)
	fmt.Fprintf(&b, "%d\n", funcNumber)
	for id, hash := range hashes {
		fname := g.hashToString[stringHash(hash)]
		fmt.Fprintf(&b, "%d %s\n", id, fname)
	}
	// findBestSolution appends only depths that contain at least one stack, and
	// the generator stops at the first depth without statistics, so depthStats
	// is a contiguous non-empty prefix of depths. Thus len(depthStats)-1 is the
	// maximum depth, and the number of depth sections below matches the
	// max_depth header expected by the compiler's profile reader.
	depth := len(g.depthStats) - 1
	fmt.Fprintf(&b, "%d\n", depth)
	for _, stat := range g.depthStats {
		fmt.Fprintf(&b, "%d\n", len(stat.stacks))
		for _, st := range stat.stacks {
			stackLen := len(st.frames)
			fmt.Fprintf(&b, "%d ", stackLen)
			for _, fr := range st.frames {
				funcId := allHashes[fr.funchash]
				fmt.Fprintf(&b, "%d %s ", funcId, fr.line)
			}
			fmt.Fprintf(&b, "%d %d\n", st.startCap, st.predictedCap)
		}
	}
	_, err := w.Write(b.Bytes())
	return err
}

func (gs *globalStat) validateStatistics() error {
	for depth, stat := range gs.depthStats {
		if len(stat.stacks) == 0 {
			return fmt.Errorf("depth %d has no stacks", depth)
		}
		maxFrames := 0
		for _, stack := range stat.stacks {
			// A stack at depth d is trimmed to at most d+1 frames. It may
			// have fewer if it has no more context to offer, but the
			// deepest stack in the section must use the full depth.
			if len(stack.frames) == 0 {
				return fmt.Errorf("stack at depth %d has no frames", depth)
			}
			if len(stack.frames) > depth+1 {
				return fmt.Errorf("stack at depth %d has %d frames, want at most %d", depth, len(stack.frames), depth+1)
			}
			if stack.startCap < 0 {
				return fmt.Errorf("stack at depth %d has negative start capacity %d", depth, stack.startCap)
			}
			if stack.predictedCap < 2 && gs.profKind != profileMemmove {
				return fmt.Errorf("stack at depth %d has predicted capacity %d, want at least 2", depth, stack.predictedCap)
			}
			if stack.startCap >= stack.predictedCap && gs.profKind != profileMemmove {
				return fmt.Errorf("stack at depth %d has start capacity %d >= predicted capacity %d", depth, stack.startCap, stack.predictedCap)
			}
			maxFrames = max(maxFrames, len(stack.frames))
		}
		if maxFrames != depth+1 {
			return fmt.Errorf("depth %d has at most %d frames, want %d", depth, maxFrames, depth+1)
		}
	}
	return nil
}
