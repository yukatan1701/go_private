package pgoir

import (
	"cmd/compile/internal/base"
	"cmd/compile/internal/ir"
	"cmd/compile/internal/types"
	"fmt"
	"go/constant"
)

func LoadMakeMapStatistics(funcs []*ir.Func, prof *SliceProfile) {
	if prof == nil {
		return
	}
	ir.VisitFuncsBottomUp(funcs, func(funcs []*ir.Func, recursive bool) {
		for _, fn := range funcs {
			loadMakeMapStatistics(fn, prof)
		}
	})
}

func loadMakeMapStatistics(fn *ir.Func, prof *SliceProfile) {
	if prof == nil || len(prof.DepthTrees) == 0 {
		return
	}
	fname := ir.LinkFuncName(fn)
	posToCall := make(map[callPos]*ir.MakeExpr)
	makeMapToHint := make(map[*ir.MakeExpr]int)
	var visit func(n ir.Node)
	visit = func(n ir.Node) {
		if n.Op() != ir.OMAKEMAP {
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
			fmt.Printf("%v: %v: found makemap statistics at depth %d (max depth %d): start cap %d, predicted cap %d\n",
				ir.Line(n), ir.FuncName(fn), statDepth, len(prof.DepthTrees)-1, stat.StartCap, stat.PredictedCap)
		}
		pos := callPos{filename: ipos.AbsFilename(), line: ipos.RelLine()}
		if call, ok := posToCall[pos]; ok && ipos.RelCol() != base.Ctxt.InnermostPos(call.Pos()).RelCol() {
			// There is already a call to growslice on this line. The profile
			// does not record columns, so appends to different slices cannot
			// be told apart; skip these calls to be safe.
			delete(makeMapToHint, call)
			if base.Debug.PGOSliceDebug > 0 {
				fmt.Printf("%v: %v: found multiple makemaps on the same line; skipping all of them\n",
					ir.Line(n), ir.FuncName(fn))
			}
		} else {
			exp := n.(*ir.MakeExpr)
			//exp.MakeMapInfo = &stat
			posToCall[pos] = exp
			makeMapToHint[exp] = stat.PredictedCap
			/*if base.Debug.PGOSliceDebug > 0 {
				fmt.Printf("Added %v: hint=%d\n", exp, stat.PredictedCap)
			}*/
		}
	}
	ir.Visit(fn, visit)
	/*if base.Debug.PGOSliceDebug > 0 {
		fmt.Printf("BEFORE:\n%+v\n", fn)
	}*/
	for mp, hint := range makeMapToHint {
		/*if base.Debug.PGOSliceDebug > 0 {
			fmt.Printf("Processing %v: hint=%d\n", mp, hint)
		}*/
		mp.Len = ir.NewBasicLit(mp.Pos(), types.Types[types.TINT], constant.MakeInt64(int64(hint*7/8)))
	}
	/*if base.Debug.PGOSliceDebug > 0 {
		fmt.Printf("AFTER:\n%+v\n", fn)
	}*/
}
