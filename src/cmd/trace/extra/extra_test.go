// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package extra

import (
	"internal/trace/event/go122"
	"internal/trace/raw"
	"internal/trace/version"
	"maps"
	"strings"
	"testing"
)

func TestReadTypeNames(t *testing.T) {
	const input = "# example.com/app\n" +
		"index=1 hash=0x00000000 size=8 pointers=true type:*main.T\n" +
		"Go type descriptors: 2\n" +
		"index=2 hash=0xFFFFFFFF size=8 pointers=false type:struct { A int }"
	got := make(map[typeHash]string)
	if err := readTypeNames(strings.NewReader(input), got); err != nil {
		t.Fatal(err)
	}
	want := map[typeHash]string{0: "*main.T", 0xffffffff: "struct { A int }"}
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestMergeAllocationsWithoutStacks(t *testing.T) {
	gen := newGeneration(1)
	for _, isSlice := range []uint64{0, 1} {
		ev := raw.Event{
			Version: version.Current,
			Ev:      go122.EvTypeAllocObject,
			Args:    []uint64{0, 42, isSlice, 16, 12, 1},
		}
		if err := gen.readTypeAllocObject(&ev); err != nil {
			t.Fatal(err)
		}
	}

	gs := globalStat{types: make(map[typeHash]*globalTypeAllocInfo)}
	if err := gs.addGeneration(gen); err != nil {
		t.Fatal(err)
	}
	got := gs.types[42]
	if got.totalObjNumber != 2 || got.objects.slotSizes[16] != 1 || got.slices.slotSizes[16] != 1 {
		t.Fatalf("allocation counts lost: %+v", got)
	}
	if len(got.objects.stacks) != 0 || len(got.slices.stacks) != 0 {
		t.Fatal("unexpected stacks for allocations whose stack record is missing")
	}
}

func TestReadTypeNamesHashCollision(t *testing.T) {
	const input = `index=1 hash=0x00000001 size=8 pointers=false type:main.First
index=2 hash=0x00000001 size=8 pointers=false type:main.Second
index=3 hash=0x00000001 size=8 pointers=false type:main.First
index=1 hash=0x00000002 size=8 pointers=false type:main.Same
index=1 hash=0x00000002 size=8 pointers=false type:main.Same
`
	got := make(map[typeHash]string)
	if err := readTypeNames(strings.NewReader(input), got); err != nil {
		t.Fatal(err)
	}
	want := map[typeHash]string{1: "<ambiguous>", 2: "main.Same"}
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
