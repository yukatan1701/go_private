// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pgoir

import (
	"cmd/compile/internal/base"
	"cmd/internal/src"
)

// MemmovePrediction matches an SSA call position against the longest
// available inlining chain. fn is the linker name of the compiled function.
func (p *SliceProfile) MemmovePrediction(fn string, pos src.XPos) (length, depth int, ok bool) {
	ipos := base.Ctxt.InnermostPos(pos)
	line := int(ipos.RelLine())
	inl := ipos.Base().InliningIndex()
	chain := make([]GrowsliceCallsite, 0, len(p.DepthTrees))
	for inl >= 0 && len(chain) < len(p.DepthTrees) {
		chain = append(chain, GrowsliceCallsite{Func: base.Ctxt.InlTree.InlinedFunction(inl).Name, Line: line})
		line = int(base.Ctxt.InnermostPos(base.Ctxt.InlTree.CallPos(inl)).RelLine())
		inl = base.Ctxt.InlTree.Parent(inl)
	}
	if len(chain) < len(p.DepthTrees) {
		chain = append(chain, GrowsliceCallsite{Func: fn, Line: line})
	}
	stat, depth, ok := findAppendStat(p, chain[0], chain, len(chain)-1)
	return stat.PredictedCap, depth, ok
}
