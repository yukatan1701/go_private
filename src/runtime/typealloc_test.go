// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.typealloc

package runtime_test

import (
	"internal/abi"
	"reflect"
	"runtime"
	"testing"
)

func TestTypeAlloc(t *testing.T) {
	type tiny byte
	type noscan [32]byte
	type small *int
	type header [512]*int
	type large [65536]byte

	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(2))
	types := []reflect.Type{
		reflect.TypeFor[tiny](), reflect.TypeFor[noscan](), reflect.TypeFor[small](),
		reflect.TypeFor[header](), reflect.TypeFor[large](),
	}
	seen := make(map[uint32]bool)
	for _, typ := range types {
		index := runtime.TypeAllocIndex((*abi.Type)(reflect.ValueOf(typ).UnsafePointer()))
		if index == 0 || seen[index] {
			t.Fatalf("invalid or duplicate index %d for %v", index, typ)
		}
		seen[index] = true
		before := runtime.TypeAllocTotal(index)
		for range 10 {
			reflect.New(typ)
		}
		runtime.GOMAXPROCS(1)
		if got := runtime.TypeAllocTotal(index) - before; got != 10 {
			t.Errorf("%v: counted %d allocations, want 10", typ, got)
		}
		runtime.GOMAXPROCS(2)
	}
}

func TestTypeAllocUnknown(t *testing.T) {
	if runtime.TypeAllocIndex(nil) != 0 {
		t.Fatal("nil type has a nonzero index")
	}
	// Reflection can copy a descriptor, including its nonzero static index.
	copied := *abi.TypeFor[int]()
	if copied.Index[0] == 0 || runtime.TypeAllocIndex(&copied) != 0 {
		t.Fatal("a copied descriptor must use the unknown bucket")
	}
}
