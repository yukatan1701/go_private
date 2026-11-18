// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package extra

import (
	"strings"
	"testing"
)

// TestFindBestSolution checks that a depth is added to depthStats only if it
// has at least one stack with a profitable prediction. Trimming always keeps at
// least one frame per stack, but findBest drops stacks that would not save
// anything. The caller stops at the first depth without statistics, so the
// emitted profile never contains an empty depth section.
//
// A depth is also only added if at least one of the remaining stacks has the
// full depth+1 frames. Deeper context that was dropped as unprofitable does not
// justify another section, so the profile stops at the last depth with real
// information (see TestFindBestSolutionDepth).
func TestFindBestSolution(t *testing.T) {
	frame := &globalFrame{str: "pkg.doAppend:17", line: "17"}
	newStat := func(chain globalChain, info *allocInfo) *globalStat {
		return &globalStat{
			globalStacks: map[stackHash]*globalStack{
				0: {
					frames: []*globalFrame{frame},
					chains: map[globalChain]*allocInfo{chain: info},
				},
			},
		}
	}

	tests := []struct {
		name       string
		gs         *globalStat
		wantAdded  bool
		wantStacks int
	}{
		{
			name: "no stacks",
			gs:   &globalStat{},
		},
		{
			name: "unprofitable stack",
			// Every slice already reaches its final capacity with a single
			// allocation, so preallocating saves neither elements nor
			// allocations.
			gs: newStat(globalChain{startCap: 0, endCap: 64}, &allocInfo{
				numChains:      100,
				totalAllocs:    100,
				totalElems:     6400,
				allocsPerChain: 1,
				elemsPerChain:  64,
			}),
		},
		{
			name: "profitable stack",
			// 0 -> 4 -> 8 takes two allocations and 12 elements. Preallocating
			// 8 takes one allocation and 8 elements.
			gs: newStat(globalChain{startCap: 0, endCap: 8}, &allocInfo{
				numChains:      100,
				totalAllocs:    200,
				totalElems:     1200,
				allocsPerChain: 2,
				elemsPerChain:  12,
			}),
			wantAdded:  true,
			wantStacks: 1,
		},
		{
			name: "several single-allocation chains for one start capacity",
			// Both 0 -> 4 and 0 -> 64 reach their final capacity with a single
			// allocation, so the start capacity is ambiguous and findBest skips
			// it. Without that skip, the 0 -> 256 chain below would be
			// profitable, so this checks the rejection path that motivated
			// stopping at the first empty depth.
			gs: &globalStat{
				globalStacks: map[stackHash]*globalStack{
					0: {
						frames: []*globalFrame{frame},
						chains: map[globalChain]*allocInfo{
							{startCap: 0, endCap: 4}:   {numChains: 30, allocsPerChain: 1, elemsPerChain: 4, totalAllocs: 30, totalElems: 120},
							{startCap: 0, endCap: 64}:  {numChains: 30, allocsPerChain: 1, elemsPerChain: 64, totalAllocs: 30, totalElems: 1920},
							{startCap: 0, endCap: 256}: {numChains: 1000, allocsPerChain: 3, elemsPerChain: 500, totalAllocs: 3000, totalElems: 500000},
						},
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			added, err := tt.gs.findBestSolution(0)
			if err != nil {
				t.Fatalf("findBestSolution(0) error: %v", err)
			}
			if added != tt.wantAdded {
				t.Errorf("findBestSolution(0) = %t, want %t", added, tt.wantAdded)
			}
			if got := len(tt.gs.depthStats); got != tt.wantStacks {
				t.Fatalf("len(depthStats) = %d, want %d", got, tt.wantStacks)
			}
			if tt.wantStacks == 0 {
				return
			}
			if got := len(tt.gs.depthStats[0].stacks); got != tt.wantStacks {
				t.Errorf("len(depthStats[0].stacks) = %d, want %d", got, tt.wantStacks)
			}
		})
	}
}

// TestFindBestSolutionDepth checks that findBestSolution keeps walking deeper
// only while some stack actually has the deeper context. A profile whose
// longest stack has one frame must stop at depth 0.
func TestFindBestSolutionDepth(t *testing.T) {
	top := &globalFrame{str: "pkg.doAppend:17", line: "17"}
	caller := &globalFrame{str: "main.main:42", line: "42"}
	other := &globalFrame{str: "pkg.other:9", line: "9"}

	profitableChain := globalChain{startCap: 0, endCap: 8}
	profitable := &allocInfo{
		numChains:      100,
		totalAllocs:    200,
		totalElems:     1200,
		allocsPerChain: 2,
		elemsPerChain:  12,
	}
	unprofitableChain := globalChain{startCap: 0, endCap: 64}
	unprofitable := &allocInfo{
		numChains:      100,
		totalAllocs:    100,
		totalElems:     6400,
		allocsPerChain: 1,
		elemsPerChain:  64,
	}

	newStack := func(frames []*globalFrame, chain globalChain, info *allocInfo) *globalStack {
		return &globalStack{
			frames: frames,
			chains: map[globalChain]*allocInfo{chain: info},
		}
	}
	newStat := func(stacks ...*globalStack) *globalStat {
		gs := &globalStat{globalStacks: make(map[stackHash]*globalStack)}
		for i, st := range stacks {
			gs.globalStacks[stackHash(i)] = st
		}
		return gs
	}
	oneFrame := newStack([]*globalFrame{other}, profitableChain, profitable)
	deepProfitable := newStack([]*globalFrame{top, caller}, profitableChain, profitable)
	deepUnprofitable := newStack([]*globalFrame{top, caller}, unprofitableChain, unprofitable)

	tests := []struct {
		name       string
		newStat    func() *globalStat
		wantDepths int // number of depth sections after walking depths 0 and 1
		wantStacks int // stacks in depth 1, when wantDepths == 2
	}{
		{
			name:       "deep context is profitable",
			newStat:    func() *globalStat { return newStat(deepProfitable, oneFrame) },
			wantDepths: 2,
			wantStacks: 2,
		},
		{
			name:       "deep context is unprofitable",
			newStat:    func() *globalStat { return newStat(deepUnprofitable, oneFrame) },
			wantDepths: 1,
		},
		{
			name:       "longest stack has one frame",
			newStat:    func() *globalStat { return newStat(oneFrame) },
			wantDepths: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gs := tt.newStat()
			added, err := gs.findBestSolution(0)
			if err != nil {
				t.Fatalf("findBestSolution(0) error: %v", err)
			}
			if !added {
				t.Fatal("findBestSolution(0) = false, want true")
			}

			added, err = gs.findBestSolution(1)
			if err != nil {
				t.Fatalf("findBestSolution(1) error: %v", err)
			}
			if wantAdded := tt.wantDepths == 2; added != wantAdded {
				t.Errorf("findBestSolution(1) = %t, want %t", added, wantAdded)
			}
			if got := len(gs.depthStats); got != tt.wantDepths {
				t.Fatalf("len(depthStats) = %d, want %d", got, tt.wantDepths)
			}
			if tt.wantDepths == 1 {
				return
			}

			depth1 := gs.depthStats[1]
			if got := len(depth1.stacks); got != tt.wantStacks {
				t.Errorf("len(depthStats[1].stacks) = %d, want %d", got, tt.wantStacks)
			}
			maxFrames := 0
			for _, st := range depth1.stacks {
				maxFrames = max(maxFrames, len(st.frames))
			}
			if maxFrames != 2 {
				t.Errorf("max frames at depth 1 = %d, want 2", maxFrames)
			}
		})
	}
}

// TestAddToGlobalFrame checks that a frame resolves its function and file names
// from the generation's string table, and that missing entries are reported
// instead of silently producing an empty function name.
func TestAddToGlobalFrame(t *testing.T) {
	fhash := hashString64("pkg.doAppend")
	dhash := hashString64("pkg.go")
	newGen := func() *generation {
		return &generation{stringIdToHash: map[int]stringHash{
			1: fhash,
			2: dhash,
		}}
	}
	newGlobal := func() *globalStat {
		return &globalStat{
			hashToString: map[stringHash]string{
				fhash: "pkg.doAppend",
				dhash: "pkg.go",
			},
			globalFrames: make(map[frameHash]*globalFrame),
		}
	}
	checkErr := func(t *testing.T, err error, want string) {
		t.Helper()
		if err == nil {
			t.Fatalf("addToGlobalFrame() = nil error, want %q", want)
		}
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err, want)
		}
	}

	t.Run("resolves frame", func(t *testing.T) {
		gf, err := newGlobal().addToGlobalFrame(newGen(), &frame{funcId: 1, fileId: 2, line: "17"})
		if err != nil {
			t.Fatalf("addToGlobalFrame() error: %v", err)
		}
		if want := "pkg.doAppend:17"; gf.str != want {
			t.Errorf("frame string = %q, want %q", gf.str, want)
		}
		if want := funcHash(fhash); gf.funcHash != want {
			t.Errorf("funcHash = %d, want %d", gf.funcHash, want)
		}
		if gf.fileHash != dhash {
			t.Errorf("fileHash = %d, want %d", gf.fileHash, dhash)
		}
	})
	t.Run("missing function string", func(t *testing.T) {
		_, err := newGlobal().addToGlobalFrame(newGen(), &frame{funcId: 99, fileId: 2, line: "17"})
		checkErr(t, err, "missing function string")
	})
	t.Run("missing function name", func(t *testing.T) {
		gs := newGlobal()
		delete(gs.hashToString, fhash)
		_, err := gs.addToGlobalFrame(newGen(), &frame{funcId: 1, fileId: 2, line: "17"})
		checkErr(t, err, "missing function name")
	})
	t.Run("missing file string", func(t *testing.T) {
		_, err := newGlobal().addToGlobalFrame(newGen(), &frame{funcId: 1, fileId: 99, line: "17"})
		checkErr(t, err, "missing file string")
	})
}
