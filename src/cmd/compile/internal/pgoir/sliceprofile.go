// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pgoir

// This file implements loading of slice profiles. A trace collected with
// GODEBUG=tracegrowslice=1 records growslice events; `go tool trace` can
// analyze those events and write a slice profile that maps append call sites
// to a predicted capacity, so that the compiler can avoid unnecessary
// intermediate allocations. See cmd/trace/extra for details.

import (
	"bufio"
	"cmd/compile/internal/base"
	"cmd/compile/internal/ir"
	"cmd/compile/internal/types"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// A GrowsliceCallsite identifies an append call site in a slice profile: the
// function containing the append and the line on which it appears.
type GrowsliceCallsite struct {
	Func string
	Line int
}

// A GrowsliceNode is one frame of an inlined call stack in a slice profile.
// The node for the append's own frame roots a tree; Callers maps each caller
// frame to the node above it, and the outermost node holds the statistics.
type GrowsliceNode struct {
	Callsite GrowsliceCallsite
	Callers  map[GrowsliceCallsite]*GrowsliceNode
	Stat     ir.AppendStat
}

// SliceProfile contains the call trees for each depth.
// The trees in DepthTrees[i] have height i+1.
type SliceProfile struct {
	Kind       ExtraProfileKind
	DepthTrees []map[GrowsliceCallsite]*GrowsliceNode
}

// LoadAppendStatistics attaches the growslice statistics in prof to the
// corresponding append call sites in funcs, so that code generation can call
// runtime.growsliceSpecial with the predicted capacity.
func LoadAppendStatistics(funcs []*ir.Func, prof *SliceProfile) {
	if prof == nil {
		return
	}
	ir.VisitFuncsBottomUp(funcs, func(funcs []*ir.Func, recursive bool) {
		for _, fn := range funcs {
			loadAppendStatistics(fn, prof)
		}
	})
}

type callPos struct {
	filename string
	line     uint
}

func loadAppendStatistics(fn *ir.Func, prof *SliceProfile) {
	if prof == nil || len(prof.DepthTrees) == 0 {
		return
	}
	fname := ir.LinkFuncName(fn)
	posToCall := make(map[callPos]*ir.CallExpr)
	var visit func(n ir.Node)
	visit = func(n ir.Node) {
		if n.Op() != ir.OAPPEND {
			return
		}
		name := fname
		parent := base.Ctxt.PosTable.Pos(n.Pos()).Base().InliningIndex()
		if parent >= 0 {
			// If the function containing the append was inlined, use its
			// actual name rather than the outermost caller's name.
			name = base.Ctxt.InlTree.InlinedFunction(parent).Name
		}
		ipos := base.Ctxt.InnermostPos(n.Pos())
		line := int(ipos.RelLine())
		cs := GrowsliceCallsite{Func: name, Line: line}
		// Build the inlining chain outwards from the function containing the
		// append, using the binary-visible relative line numbers that the
		// profile records (see the note on line numbers in irgraph.go).
		inlChain := []GrowsliceCallsite{}
		parentLine := line
		for inlIndex := parent; inlIndex >= 0; inlIndex = base.Ctxt.InlTree.Parent(inlIndex) {
			parentName := base.Ctxt.InlTree.InlinedFunction(inlIndex).Name
			inlChain = append(inlChain, GrowsliceCallsite{Func: parentName, Line: parentLine})
			parentLine = int(base.Ctxt.InnermostPos(base.Ctxt.InlTree.CallPos(inlIndex)).RelLine())
		}
		inlChain = append(inlChain, GrowsliceCallsite{Func: fname, Line: parentLine})

		// A profile does not necessarily contain an entry at every depth for
		// every call site: the generator keeps only profitable stacks, and the
		// tree at a deeper depth may not contain this call site's inlining
		// chain. Try the most specific depth first, then fall back to shallower
		// depths, which still carry valid but less precise statistics for the
		// same call site. A missing entry is not an error; it just means there
		// is nothing to specialize here.
		depth := min(len(inlChain), len(prof.DepthTrees)) - 1
		stat, statDepth, ok := findAppendStat(prof, cs, inlChain, depth)
		if !ok {
			return
		}
		if base.Debug.PGOSliceDebug > 0 {
			fmt.Printf("%v: %v: found append statistics at depth %d (max depth %d): start cap %d, predicted cap %d\n",
				ir.Line(n), ir.FuncName(fn), statDepth, len(prof.DepthTrees)-1, stat.StartCap, stat.PredictedCap)
		}
		pos := callPos{filename: ipos.AbsFilename(), line: ipos.RelLine()}
		if call, ok := posToCall[pos]; ok && ipos.RelCol() != base.Ctxt.InnermostPos(call.Pos()).RelCol() {
			// There is already a call to growslice on this line. The profile
			// does not record columns, so appends to different slices cannot
			// be told apart; skip these calls to be safe.
			call.AppendInfo = nil
			if base.Debug.PGOSliceDebug > 0 {
				fmt.Printf("%v: %v: found multiple appends on the same line; skipping all of them\n",
					ir.Line(n), ir.FuncName(fn))
			}
		} else {
			exp := n.(*ir.CallExpr)
			exp.AppendInfo = &stat
			posToCall[pos] = exp
		}
	}

	ir.Visit(fn, visit)
}

// findAppendStat returns the statistics recorded for the append call site cs
// in prof. It starts at the most specific inlining depth and falls back to
// shallower depths when the profile has no complete chain for cs at that
// depth. inlChain is ordered from the function containing the append
// (inlChain[0]) outwards through its callers, so the depth-d entry for cs is
// reached by following inlChain[1] through inlChain[d].
func findAppendStat(prof *SliceProfile, cs GrowsliceCallsite, inlChain []GrowsliceCallsite, depth int) (ir.AppendStat, int, bool) {
	for d := depth; d >= 0; d-- {
		node, ok := prof.DepthTrees[d][cs]
		if !ok || node == nil {
			continue
		}
		complete := true
		for i := 1; i <= d; i++ {
			caller, ok := node.Callers[inlChain[i]]
			if !ok {
				complete = false
				break
			}
			node = caller
		}
		if complete {
			return node.Stat, d, true
		}
	}
	return ir.AppendStat{}, 0, false
}

type ExtraProfileKind uint8

const (
	ExtraProfileSlice ExtraProfileKind = iota
	ExtraProfileMap
	ExtraProfileMemmove
)

// NewSliceProfile loads a slice profile from profileFile. See the profile
// structure in cmd/trace/extra/profile.go.
func NewSliceProfile(profileFile string, kind ExtraProfileKind) (*SliceProfile, error) {
	const wantSliceHdr = "EXTRA SLICE PROFILE V1\n"
	const wantMapHdr = "EXTRA MAP PROFILE V1\n"
	const wantMemmoveHdr = "EXTRA MEMMOVE PROFILE V1\n"
	var wantHdr string
	switch kind {
	case ExtraProfileSlice:
		wantHdr = wantSliceHdr
	case ExtraProfileMap:
		wantHdr = wantMapHdr
	case ExtraProfileMemmove:
		wantHdr = wantMemmoveHdr
	default:
		return nil, fmt.Errorf("unknown profile kind: %v", kind)
	}
	f, err := os.Open(profileFile)
	if err != nil {
		return nil, fmt.Errorf("error opening slice profile: %w", err)
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Split(bufio.ScanLines)

	// nextLine returns the next line of the profile. bufio.Scanner reports a
	// premature end of file by returning false with a nil error; turn that
	// into an explicit error so that truncated profiles fail with a clear
	// message instead of an unrelated parse error on an empty line.
	nextLine := func(what string) (string, error) {
		if scanner.Scan() {
			return scanner.Text(), nil
		}
		if err := scanner.Err(); err != nil {
			return "", fmt.Errorf("slice profile is corrupted: %w", err)
		}
		return "", fmt.Errorf("slice profile is corrupted: unexpected end of file while reading %s", what)
	}

	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return nil, fmt.Errorf("error reading slice profile: %w", err)
		}
		return nil, fmt.Errorf("slice profile is missing its header")
	}
	if gotHdr := scanner.Text() + "\n"; gotHdr != wantHdr {
		return nil, fmt.Errorf("malformed slice profile header: got %q, want %q", gotHdr, wantHdr)
	}

	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return nil, fmt.Errorf("error reading slice profile: %w", err)
		}
		return nil, fmt.Errorf("slice profile is missing the function count")
	}
	funcNumber, err := strconv.Atoi(scanner.Text())
	if err != nil {
		return nil, fmt.Errorf("error reading slice profile: %w", err)
	}
	if funcNumber < 0 {
		if funcNumber == -1 {
			// -1 is how an empty profile is encoded.
			if base.Debug.PGOSliceDebug > 0 {
				base.Warn("slice profile contains no statistics.")
			}
			return nil, nil
		}
		return nil, fmt.Errorf("slice profile is corrupted: invalid function count %d", funcNumber)
	}

	idToFunc := make(map[int]string)
	for i := 0; i < funcNumber; i++ {
		line, err := nextLine("function table")
		if err != nil {
			return nil, err
		}
		tokens := strings.SplitN(line, " ", 2)
		if len(tokens) < 2 {
			return nil, fmt.Errorf("slice profile is corrupted: malformed function table entry %q", line)
		}
		id, err := strconv.Atoi(tokens[0])
		if err != nil {
			return nil, fmt.Errorf("slice profile is corrupted: %w", err)
		}
		idToFunc[id] = tokens[1]
	}

	line, err := nextLine("max depth")
	if err != nil {
		return nil, err
	}
	maxDepth, err := strconv.Atoi(line)
	if err != nil {
		return nil, fmt.Errorf("error reading slice profile: %w", err)
	}
	if maxDepth < 0 {
		return nil, fmt.Errorf("slice profile is corrupted: invalid max depth %d (must be at least 0)", maxDepth)
	}

	// The number of depths comes from the file, so do not preallocate for it:
	// a corrupt max depth would otherwise trigger a huge allocation before
	// the truncated file is noticed. nextLine reports the truncation instead.
	var sp SliceProfile

	for depth := 0; depth <= maxDepth; depth++ {
		line, err := nextLine("depth header")
		if err != nil {
			return nil, err
		}
		stackNum, err := strconv.Atoi(line)
		if err != nil {
			return nil, fmt.Errorf("error reading slice profile: %w", err)
		}
		if stackNum < 0 {
			return nil, fmt.Errorf("slice profile is corrupted: invalid stack count: %d", stackNum)
		}
		tree := make(map[GrowsliceCallsite]*GrowsliceNode)
		for j := 0; j < stackNum; j++ {
			line, err := nextLine("stack")
			if err != nil {
				return nil, err
			}
			tokens := strings.Split(line, " ")
			// A line consists of `stackLen` frames {func_id, line} and a pair
			// {start_cap, predicted_cap}:
			// stackLen func_id_1 line_1 ... func_id_n line_n start_cap predicted_cap
			tokIndex := 0
			stackLen, err := strconv.Atoi(tokens[tokIndex])
			if err != nil {
				return nil, fmt.Errorf("slice profile is corrupted: %w", err)
			}
			if stackLen < 1 {
				return nil, fmt.Errorf("slice profile is corrupted: invalid stack length %d (must be at least 1)", stackLen)
			} else if stackLen != depth+1 {
				return nil, fmt.Errorf("slice profile is corrupted: stack at depth %d has %d frames, want %d", depth, stackLen, depth+1)
			}
			tokNumber := 1 + stackLen*2 + 2
			if len(tokens) != tokNumber {
				return nil, fmt.Errorf("slice profile is corrupted: expected %d fields, got %d", tokNumber, len(tokens))
			}
			tokIndex++
			var prev, cur *GrowsliceNode
			for k := 0; k < stackLen; k++ {
				funcId, err := strconv.Atoi(tokens[tokIndex])
				if err != nil {
					return nil, fmt.Errorf("slice profile is corrupted: %w", err)
				}
				line, err := strconv.Atoi(tokens[tokIndex+1])
				if err != nil {
					return nil, fmt.Errorf("slice profile is corrupted: %w", err)
				}
				tokIndex += 2

				fname, ok := idToFunc[funcId]
				if !ok {
					return nil, fmt.Errorf("slice profile is corrupted: function ID %d not found", funcId)
				}
				if line < 0 {
					return nil, fmt.Errorf("slice profile is corrupted: invalid line number %d", line)
				}
				cs := GrowsliceCallsite{Func: fname, Line: line}
				if k == 0 {
					if _, ok := tree[cs]; !ok {
						tree[cs] = &GrowsliceNode{Callsite: cs, Callers: make(map[GrowsliceCallsite]*GrowsliceNode)}
					}
					cur = tree[cs]
				} else {
					// Reuse the existing caller node, or create one.
					if _, ok := prev.Callers[cs]; !ok {
						prev.Callers[cs] = &GrowsliceNode{Callsite: cs, Callers: make(map[GrowsliceCallsite]*GrowsliceNode)}
					}
					cur = prev.Callers[cs]
				}
				prev = cur
			}
			startCap, err := strconv.Atoi(tokens[tokIndex])
			if err != nil {
				return nil, fmt.Errorf("slice profile is corrupted: %w", err)
			}
			tokIndex++
			predCap, err := strconv.Atoi(tokens[tokIndex])
			if err != nil {
				return nil, fmt.Errorf("slice profile is corrupted: %w", err)
			}
			if kind == ExtraProfileMemmove {
				if predCap < 0 || (types.PtrSize == 4 && uint64(predCap) > 1<<32-1) {
					return nil, fmt.Errorf("memmove profile has invalid predicted length %d", predCap)
				}
			} else {
				prev.Stat.StartCap = startCap
			}
			prev.Stat.PredictedCap = predCap
		}
		sp.DepthTrees = append(sp.DepthTrees, tree)
	}

	var printNode func(n *GrowsliceNode, depth int)
	printNode = func(n *GrowsliceNode, depth int) {
		prefix := strings.Repeat(". ", depth)
		fmt.Printf("%s%s:%d", prefix, n.Callsite.Func, n.Callsite.Line)
		if len(n.Callers) == 0 {
			fmt.Printf(" (start cap %d, predicted cap %d)\n", n.Stat.StartCap, n.Stat.PredictedCap)
		} else {
			fmt.Printf("\n")
		}
		for _, caller := range n.Callers {
			printNode(caller, depth+1)
		}
	}

	if base.Debug.PGOSliceDebug > 1 {
		fmt.Printf("loaded slice profile:\n")
		for i, tree := range sp.DepthTrees {
			fmt.Printf("depth %d:\n", i)
			for _, root := range tree {
				printNode(root, 0)
			}
		}
	}
	sp.Kind = kind
	return &sp, nil
}
