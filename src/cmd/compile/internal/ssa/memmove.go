// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ssa

import (
	"fmt"
	"internal/buildcfg"
	"strings"

	"cmd/compile/internal/base"
	"cmd/compile/internal/ir"
	"cmd/compile/internal/pgoir"
	"cmd/compile/internal/types"
	"cmd/internal/obj"
)

// MemmoveProfile is set before functions are compiled in parallel.
var MemmoveProfile *pgoir.SliceProfile

func specializeMemmove(f *Func) {
	if MemmoveProfile == nil || len(MemmoveProfile.DepthTrees) == 0 {
		return
	}
	if base.Debug.PGOMemmoveNoRuntime == 1 && base.Flag.CompilingRuntime {
		return
	}

	type site struct {
		line uint
		inl  int
	}
	type candidate struct {
		move *Value
		site site
	}
	counts := make(map[site]int)
	results := make(map[*Value]*Value)
	var candidates []candidate
	for _, b := range f.Blocks {
		for _, v := range b.Values {
			if v.Op == OpSelectN && v.Type == types.TypeMem && memmoveCall(v.Args[0]) != nil {
				results[v.Args[0]] = v
			}
			if memmoveCall(v) != nil {
				pos := base.Ctxt.InnermostPos(v.Pos)
				key := site{pos.RelLine(), pos.Base().InliningIndex()}
				counts[key]++
				candidates = append(candidates, candidate{v, key})
			}
		}
	}
	if len(candidates) == 0 {
		return
	}

	fn := ir.LinkFuncName(f.fe.Func())
	for _, candidate := range candidates {
		move := candidate.move
		result := results[move]
		// The profile contains line numbers, so distinct calls on the
		// same line within one inlining instance are ambiguous.
		if counts[candidate.site] != 1 || move.Uses != 1 || result == nil || result.Block != move.Block {
			continue
		}
		length, depth, ok := MemmoveProfile.MemmovePrediction(fn, move.Pos)
		if !ok {
			continue
		}
		call := memmoveCall(move)
		var dst, src *Value
		if call.ABIInfo().InRegistersUsed() == 3 {
			dst, src = move.Args[0], move.Args[1]
		}
		// Use the same size and overlap checks as the constant memmove
		// rules. Stack argument loads don't provide proof of disjointness.
		action := "inline move"
		var target string
		if length == 0 {
			action = "zero-length bypass"
		} else if !IsInlinableMemmove(dst, src, int64(length), f.Config) {
			if base.Debug.SpecialMemmove == 0 {
				target = specializedMemmoveName(f.Config.arch, length)
			}
			if target == "" {
				if base.Debug.PGOMemmoveDebug > 0 {
					reason := "no " + f.Config.arch + " runtime entry point"
					if base.Debug.SpecialMemmove != 0 {
						reason = "specialized calls disabled"
					}
					f.Warnl(move.Pos, "skipping memmove specialization for length %d bytes in %s (profile depth %d): cannot inline and %s", length, fn, depth, reason)
				}
				continue
			}
			action = "call runtime." + target
		}
		specializeMemmoveCall(f, move, result, call, int64(length), target)
		if base.Debug.PGOMemmoveDebug > 0 {
			f.Warnl(move.Pos, "specialized memmove for length %d bytes in %s (profile depth %d): %s", length, fn, depth, action)
		}
	}
}

// specializedMemmoveName matches the ranges in runtime's specialized memmove assembly.
func specializedMemmoveName(arch string, length int) string {
	var limits []int
	switch arch {
	case "amd64":
		if buildcfg.GOOS != "plan9" {
			limits = []int{2, 3, 4, 7, 8, 16, 32, 64, 128, 256}
		}
	case "arm64":
		limits = []int{1, 3, 7, 16, 32, 64, 96, 128}
	}
	min := 1
	for _, max := range limits {
		if length >= min && length <= max {
			if min == max {
				return fmt.Sprintf("memmove_%d", min)
			}
			return fmt.Sprintf("memmove_%d_%d", min, max)
		}
		min = max + 1
	}
	return ""
}

func specializeMemmoveCall(f *Func, move, result *Value, call *AuxCall, length int64, target string) {
	b := move.Block
	pos := move.Pos.WithNotStmt()
	cold := f.NewBlock(BlockPlain)
	join := f.NewBlock(b.Kind)
	cold.Pos, join.Pos = pos, b.Pos
	join.Aux, join.AuxInt, join.Likely = b.Aux, b.AuxInt, b.Likely
	join.CopyControls(b)
	for _, edge := range b.Succs {
		join.Succs = append(join.Succs, edge)
		edge.b.Preds[edge.i].b = join
	}
	b.Succs = b.Succs[:0]

	// Move values that consume the call's memory result to the join.
	// Phi arguments come from predecessors, even for a loop backedge.
	after := map[*Value]bool{result: true}
	var dependsOnResult func(*Value) bool
	dependsOnResult = func(v *Value) bool {
		if v.Block != b || v.Op == OpPhi {
			return false
		}
		if depends, ok := after[v]; ok {
			return depends
		}
		for _, arg := range v.Args {
			if dependsOnResult(arg) {
				after[v] = true
				return true
			}
		}
		after[v] = false
		return false
	}
	for _, v := range b.Values {
		dependsOnResult(v)
	}
	keep := b.Values[:0]
	for _, v := range b.Values {
		switch {
		case v == move:
			v.Block = cold
			cold.Values = append(cold.Values, v)
		case after[v]:
			v.Block = join
			join.Values = append(join.Values, v)
		default:
			keep = append(keep, v)
		}
	}
	clear(b.Values[len(keep):])
	b.Values = keep

	firstNew := len(b.Values)
	args, _ := memmoveArgs(f, b, move, call)
	constOp, eqOp := OpConst64, OpEq64
	constLength := length
	if f.Config.PtrSize == 4 {
		constOp, eqOp = OpConst32, OpEq32
		constLength = int64(int32(length))
	}
	size := b.NewValue0I(pos, constOp, f.Config.Types.Uintptr, constLength)
	equal := b.NewValue2(pos, eqOp, f.Config.Types.Bool, args[2], size)
	b.Reset(BlockIf)
	b.Pos = pos
	b.SetControl(equal)
	b.Likely = BranchLikely

	mem := move.MemoryArg()
	hotMem := mem
	if length == 0 {
		b.AddEdgeTo(join)
	} else {
		hot := f.NewBlock(BlockPlain)
		hot.Pos = pos
		b.AddEdgeTo(hot)
		hot.AddEdgeTo(join)
		if target != "" {
			// The range entry point uses the same ABI and arguments as memmove.
			aux := StaticAuxCall(base.PkgLinksym("runtime", target, obj.ABIInternal), call.ABIInfo())
			hotCall := hot.NewValue0A(pos, move.Op, move.Type, aux)
			hotCall.AuxInt = move.AuxInt
			hotCall.AddArgs(move.Args...)
			hotMem = hot.NewValue1I(pos, OpSelectN, types.TypeMem, 0, hotCall)
		} else {
			// Use the byte-aligned Move produced by the generic memmove rules.
			hotMem = hot.NewValue3I(pos, OpMove, types.TypeMem, length, args[0], args[1], mem)
			hotMem.Aux = types.Types[types.TUINT8]
		}
	}
	b.AddEdgeTo(cold)
	cold.AddEdgeTo(join)
	coldMem := cold.NewValue1I(pos, OpSelectN, types.TypeMem, 0, move)
	result.reset(OpPhi)
	result.AddArgs(hotMem, coldMem)

	lowerMemmoveValues(b, firstNew)
	for f.Config.lowerBlock(b) {
		lowerMemmoveValues(b, firstNew)
	}
	if length != 0 {
		lowerMemmoveValues(hotMem.Block, 0)
	}
}

func memmoveCall(v *Value) *AuxCall {
	if !v.Op.IsCall() || v.Op.IsTailCall() {
		return nil
	}
	call, ok := v.Aux.(*AuxCall)
	if !ok || call.Fn != ir.Syms.Memmove {
		return nil
	}
	return call
}

// memmoveArgs retrieves the original arguments, including any ABI stack
// arguments already stored in the outgoing argument area.
func memmoveArgs(f *Func, b *Block, move *Value, call *AuxCall) (args, slots [3]*Value) {
	mem := move.MemoryArg()
	pos := move.Pos.WithNotStmt()
	regArg := 0
	for i := range args {
		if len(call.RegsOfArg(int64(i))) != 0 {
			args[i] = move.Args[regArg]
			regArg++
			continue
		}
		sp, _ := f.spSb()
		t := call.TypeOfArg(int64(i))
		slots[i] = b.NewValue1I(pos, OpOffPtr, t.PtrTo(), call.OffsetOfArg(int64(i)), sp)
		args[i] = b.NewValue2(pos, OpLoad, t, slots[i], mem)
	}
	return args, slots
}

func lowerMemmoveValues(b *Block, first int) {
	for i := first; i < len(b.Values); i++ {
		for b.Func.Config.lowerValue(b.Values[i]) {
		}
	}
}

func instrumentMemmove(f *Func) {
	mode := base.Debug.InstrMemmove
	if (mode != 1 && mode != 2) || f.NoSplit {
		return
	}
	if base.Ctxt.Pkgpath == "runtime" {
		if mode != 2 {
			return
		}
	} else if base.Flag.CompilingRuntime {
		return
	}

	lengthType := f.Config.Types.Uintptr
	var traceCall *AuxCall
	for _, b := range f.Blocks {
		for _, move := range b.Values {
			call := memmoveCall(move)
			if call == nil {
				continue
			}
			pos := move.Pos.WithNotStmt()
			if inl := base.Ctxt.InnermostPos(pos).Base().InliningIndex(); mode == 1 && inl >= 0 &&
				strings.HasPrefix(base.Ctxt.InlTree.InlinedFunction(inl).Name, "runtime.") {
				continue
			}
			if traceCall == nil {
				traceABI := f.ABIDefault.ABIAnalyzeTypes([]*types.Type{lengthType}, nil)
				traceCall = StaticAuxCall(ir.Syms.TraceMemmove, traceABI)
			}

			mem := move.MemoryArg()
			firstNew := len(b.Values)
			// A trace call can overwrite the outgoing argument area. Load any
			// stack arguments before tracing and restore them before the move.
			args, slots := memmoveArgs(f, b, move, call)

			trace := b.NewValue0A(pos, move.Op, types.TypeResultMem, traceCall)
			trace.AuxInt = traceCall.ArgWidth()
			if len(traceCall.RegsOfArg(0)) == 0 {
				sp, _ := f.spSb()
				addr := b.NewValue1I(pos, OpOffPtr, lengthType.PtrTo(), traceCall.OffsetOfArg(0), sp)
				mem = b.NewValue3A(pos, OpStore, types.TypeMem, lengthType, addr, args[2], mem)
			} else {
				trace.AddArg(args[2])
			}
			trace.AddArg(mem)

			mem = b.NewValue1I(pos, OpSelectN, types.TypeMem, 0, trace)
			for i, addr := range slots {
				if addr != nil {
					mem = b.NewValue3A(pos, OpStore, types.TypeMem, args[i].Type, addr, args[i], mem)
				}
			}
			move.SetArg(len(move.Args)-1, mem)

			// Lower just the new values. The existing memmove has already
			// gone through every rewrite that could replace it.
			lowerMemmoveValues(b, firstNew)
		}
	}
}
