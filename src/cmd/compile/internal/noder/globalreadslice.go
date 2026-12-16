// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package noder

import (
	"go/constant"

	"cmd/compile/internal/base"
	"cmd/compile/internal/syntax"
	"cmd/compile/internal/types2"
)

// Inspect typed syntax so that even uninstantiated generic functions count.
func (pw *pkgWriter) reportGlobalReadSlices(noders []*noder) {
	candidates := make(map[types2.Object]bool)
	for _, init := range pw.info.InitOrder {
		if len(init.Lhs) != 1 {
			continue
		}
		v := init.Lhs[0]
		if v.Exported() || v.Name() == "_" {
			continue
		}
		if _, linked := pw.linknames[v]; linked {
			continue
		}
		if _, ok := v.Type().Underlying().(*types2.Slice); ok && pw.nonemptySliceInit(init.Rhs) {
			candidates[v] = true
		}
	}
	if len(candidates) == 0 {
		return
	}

	var path []syntax.Node
	for _, p := range noders {
		syntax.Inspect(p.file, func(n syntax.Node) bool {
			if n == nil {
				path = path[:len(path)-1]
				return false
			}
			if name, ok := n.(*syntax.Name); ok {
				v := pw.info.Uses[name]
				if candidates[v] && !pw.readOnlySliceUse(name, path) {
					delete(candidates, v)
				}
				return false
			}
			path = append(path, n)
			return true
		})
	}
	for _, init := range pw.info.InitOrder {
		if v := init.Lhs[0]; candidates[v] {
			base.WarnfAt(pw.m.pos(v), "read-only global slice %s", v.Name())
		}
	}
}

func (pw *pkgWriter) nonemptySliceInit(x syntax.Expr) bool {
	switch x := syntax.Unparen(x).(type) {
	case *syntax.CompositeLit:
		return base.Debug.GlobalReadSlice == 1 && len(x.ElemList) > 0
	case *syntax.CallExpr:
		if base.Debug.GlobalReadSlice == 1 && x.Fun.GetTypeInfo().IsType() {
			v := x.ArgList[0].GetTypeInfo().Value
			return v != nil && v.Kind() == constant.String && constant.StringVal(v) != ""
		}
		if pw.isBuiltin(x.Fun, "make") {
			for _, size := range x.ArgList[1:] {
				if v := size.GetTypeInfo().Value; v != nil && constant.Sign(v) > 0 {
					return true
				}
			}
		}
	}
	return false
}

// Follow subslices until they are consumed. Once indexed, a value can be
// copied freely, but assignments and address-taking can modify the backing array.
func (pw *pkgWriter) readOnlySliceUse(name *syntax.Name, path []syntax.Node) bool {
	var child syntax.Node = name
	indexed := false
	for i := len(path) - 1; i >= 0; i-- {
		parent := path[i]
		switch p := parent.(type) {
		case *syntax.ParenExpr, *syntax.ListExpr:
		case *syntax.SliceExpr:
			if p.X != child {
				return indexed
			}
			if indexed {
				return false // Slicing an array element can expose its storage.
			}
		case *syntax.IndexExpr:
			if p.X != child {
				return indexed
			}
			indexed = true
		case *syntax.SelectorExpr:
			sel := pw.info.Selections[p]
			if !indexed || sel == nil || sel.Kind() != types2.FieldVal {
				return false // A method can mutate its receiver.
			}
		case *syntax.AssignStmt:
			return indexed && p.Lhs != child
		case *syntax.RangeClause:
			return p.X == child
		case *syntax.Operation:
			if indexed {
				return p.Op != syntax.And || p.Y != nil
			}
			return p.Op == syntax.Eql || p.Op == syntax.Neq
		case *syntax.CallExpr:
			if indexed || pw.isBuiltin(p.Fun, "len") || pw.isBuiltin(p.Fun, "cap") {
				return true
			}
			if pw.isBuiltin(p.Fun, "copy") || (p.HasDots && pw.isBuiltin(p.Fun, "append")) {
				return p.ArgList[1] == child
			}
			if p.Fun.GetTypeInfo().IsType() {
				t, ok := pw.info.TypeOf(p).Underlying().(*types2.Basic)
				return ok && t.Kind() == types2.String
			}
			return false
		default:
			return indexed
		}
		child = parent
	}
	return false
}
