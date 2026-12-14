// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gc

import (
	"go/constant"

	"cmd/compile/internal/base"
	"cmd/compile/internal/ir"
)

// reportLocalMaps examines typed IR before inlining can hide calls that
// receive a map and before lowering expands map literals into writes.
func reportLocalMaps(funcs []*ir.Func) {
	for _, fn := range funcs {
		var candidates []*ir.AssignStmt
		readOnly := make(map[*ir.Name]*ir.AssignStmt)
		ir.VisitList(fn.Body, func(n ir.Node) {
			as, ok := n.(*ir.AssignStmt)
			if !ok {
				return
			}
			name, ok := as.X.(*ir.Name)
			if !ok || name.Class != ir.PAUTO || name.Defn != as || !constantMapLiteral(as.Y) {
				return
			}
			candidates = append(candidates, as)
			readOnly[name] = as
		})
		if len(candidates) == 0 {
			continue
		}

		ir.VisitList(fn.Body, func(n ir.Node) {
			if clo, ok := n.(*ir.ClosureExpr); ok {
				for _, name := range clo.Func.ClosureVars {
					delete(readOnly, name.Canonical())
				}
			}
			ir.DoChildren(n, func(child ir.Node) bool {
				name, ok := child.(*ir.Name)
				if !ok {
					return false
				}
				if def := readOnly[name]; def != nil && !localMapRead(n, name, def) {
					delete(readOnly, name)
				}
				return false
			})
		})
		for _, as := range candidates {
			name := as.X.(*ir.Name)
			if readOnly[name] != nil {
				base.WarnfAt(as.Pos(), "local map %s in %s is read-only after initialization (zero-based consecutive keys: %t)", name.Sym().Name, ir.FuncName(fn), zeroBasedMapKeys(as.Y.(*ir.CompLitExpr)))
			}
		}
	}
}

// zeroBasedMapKeys reports whether lit has a nonempty integer key set 0..n-1.
// Type checking already rejected duplicate integer keys.
func zeroBasedMapKeys(lit *ir.CompLitExpr) bool {
	if len(lit.List) == 0 || !lit.Type().Key().IsInteger() {
		return false
	}
	for _, entry := range lit.List {
		key := entry.(*ir.KeyExpr).Key
		value, ok := constant.Uint64Val(key.Val())
		if !ok || value >= uint64(len(lit.List)) {
			return false
		}
	}
	return true
}

func constantMapLiteral(n ir.Node) bool {
	lit, ok := n.(*ir.CompLitExpr)
	if !ok || lit.Op() != ir.OMAPLIT {
		return false
	}
	for _, entry := range lit.List {
		kv, ok := entry.(*ir.KeyExpr)
		if !ok || !constantMapOperand(kv.Key) || !constantMapOperand(kv.Value) {
			return false
		}
	}
	return true
}

// Interface-typed entries may box a constant during type checking.
func constantMapOperand(n ir.Node) bool {
	if conv, ok := n.(*ir.ConvExpr); ok && conv.Op() == ir.OCONVIFACE {
		n = conv.X
	}
	return ir.IsConstNode(n)
}

func localMapRead(parent ir.Node, name *ir.Name, def *ir.AssignStmt) bool {
	switch n := parent.(type) {
	case *ir.Decl:
		return n.X == name
	case *ir.AssignStmt:
		return n == def && n.X == name
	case *ir.IndexExpr:
		return n.Op() == ir.OINDEXMAP && n.X == name && !n.Assigned
	case *ir.UnaryExpr:
		return n.Op() == ir.OLEN && n.X == name
	case *ir.RangeStmt:
		return n.X == name && n.Key != name && n.Value != name
	case *ir.BinaryExpr:
		return (n.Op() == ir.OEQ || n.Op() == ir.ONE) &&
			(n.X == name && ir.IsNil(n.Y) || n.Y == name && ir.IsNil(n.X))
	}
	return false
}
