// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ssacompile

import (
	"strings"

	"cmd/compile/internal/base"
	"cmd/compile/internal/ir"
	"cmd/compile/internal/ssa"
	"cmd/compile/internal/ssa/ssaop"
	"cmd/compile/internal/types"
)

func instrumentMemmove(f *ssa.Func) {
	if base.Debug.InstrMemmove != 1 || base.Ctxt.Pkgpath == "runtime" || base.Flag.CompilingRuntime || f.NoSplit {
		return
	}

	lengthType := f.Config.Types.Uintptr
	var traceCall *ssa.AuxCall
	for _, b := range f.Blocks {
		for _, move := range b.Values {
			if !move.Op.IsCall() || move.Op.IsTailCall() {
				continue
			}
			call, ok := move.Aux.(*ssa.AuxCall)
			if !ok || call.Fn != ir.Syms.Memmove {
				continue
			}
			pos := move.Pos.WithNotStmt()
			if inl := base.Ctxt.InnermostPos(pos).Base().InliningIndex(); inl >= 0 &&
				strings.HasPrefix(base.Ctxt.InlTree.InlinedFunction(inl).Name, "runtime.") {
				continue
			}
			if traceCall == nil {
				traceABI := f.ABIDefault.ABIAnalyzeTypes([]*types.Type{lengthType}, nil)
				traceCall = ssa.StaticAuxCall(ir.Syms.TraceMemmove, traceABI)
			}

			mem := move.MemoryArg()
			firstNew := len(b.Values)
			// A trace call can overwrite the outgoing argument area. Load any
			// stack arguments before tracing and restore them before the move.
			var args, slots [3]*ssa.Value
			regArg := 0
			for i := range args {
				if len(call.RegsOfArg(int64(i))) != 0 {
					args[i] = move.Args[regArg]
					regArg++
					continue
				}
				sp, _ := f.SpSb()
				t := call.TypeOfArg(int64(i))
				slots[i] = b.NewValue1I(pos, ssaop.OpOffPtr, t.PtrTo(), call.OffsetOfArg(int64(i)), sp)
				args[i] = b.NewValue2(pos, ssaop.OpLoad, t, slots[i], mem)
			}

			trace := b.NewValue0A(pos, move.Op, types.TypeResultMem, traceCall)
			trace.AuxInt = traceCall.ArgWidth()
			if len(traceCall.RegsOfArg(0)) == 0 {
				sp, _ := f.SpSb()
				addr := b.NewValue1I(pos, ssaop.OpOffPtr, lengthType.PtrTo(), traceCall.OffsetOfArg(0), sp)
				mem = b.NewValue3A(pos, ssaop.OpStore, types.TypeMem, lengthType, addr, args[2], mem)
			} else {
				trace.AddArg(args[2])
			}
			trace.AddArg(mem)

			mem = b.NewValue1I(pos, ssaop.OpSelectN, types.TypeMem, 0, trace)
			for i, addr := range slots {
				if addr != nil {
					mem = b.NewValue3A(pos, ssaop.OpStore, types.TypeMem, args[i].Type, addr, args[i], mem)
				}
			}
			move.SetArg(len(move.Args)-1, mem)

			// Lower just the new values. The existing memmove has already
			// gone through every rewrite that could replace it.
			for i := firstNew; i < len(b.Values); i++ {
				for f.Config.LowerValue(b.Values[i]) {
				}
			}
		}
	}
}
