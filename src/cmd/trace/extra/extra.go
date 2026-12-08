// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package extra

// A trace may contain extra events for experimental features, such as
// collecting statistics about calls to runtime.growslice. Only that feature is
// implemented for now, though support for growing maps can be added later.
//
// Consider the following example:
//
// func doAppend(a []int, n int) []int {
//     for i := range n {
//         a = append(a, i) // stack=1
//     }
//     return a
// }
//
// The possible values of n are not known at compile time, but they can be
// observed while collecting a trace. The events look like this:
//
// Growslice dt=dt_1 oldPtr=ptr_1 newPtr=ptr_2 oldCap=4 newCap=8 stack=1
// Growslice dt=dt_2 oldPtr=ptr_2 newPtr=ptr_3 oldCap=8 newCap=16 stack=1
// ...
// Growslice dt=dt_k oldPtr=ptr_m newPtr=ptr_n oldCap=256 newCap=512 stack=1
//
// The first call to runtime.growslice occurred at the call site associated
// with stack 1. The following events show that this slice reaches a maximum
// capacity of 512 elements. Different slices can be distinguished by following
// pointer chains like this:
//
// [ptr_1, ptr_2, ..., ptr_m, ptr_n]
//
// Each pointer chain has a corresponding capacity sequence:
//
// [4, 8, 16, ..., 256, 512]
//
// After extracting all chains from the trace, we can compute an optimal
// capacity to preallocate for the slice. In this example, stack=1 has the
// following capacity distribution:
//
// 80% of slices: max capacity = 32
// 20% of slices: max capacity = 512
//
// We then compute the geometric mean and pick the nearest capacity, which is
// capacity=32 in this case.
//
// This is the simple case. With more context, the estimate can be more
// accurate: if doAppend is inlined, we can group the chains by call site:
//
// if cond {
//     doAppend(a, 32)    // optimal capacity = 32 at this call site
// } else {
//     doAppend(a, 512)   // optimal capacity = 512
// }
//
// Once the statistics are computed, we write a special profile to stdout:
// go tool trace -profextra=slice ./trace.out > slice.prof
//
// Because we rely on pointer chains rather than on call sites alone, sequential
// appends are handled too:
//
// b = append(b, str1...) // statistics are calculated for the first
//                        // call site of the chain (the "root stack")
// b = append(b, str2...)
// b = append(b, str3...)

import (
	"bufio"
	"errors"
	"fmt"
	"internal/trace/event/go122"
	"internal/trace/raw"
	"io"
	"os"
)

func ProcessExtraTrace(trc io.Reader, traceListFile string, tableFile string) error {
	readers := make([]*raw.Reader, 0)
	if traceListFile != "" {
		tracelistf, err := os.Open(traceListFile)
		if err != nil {
			return fmt.Errorf("failed to open trace list file: %w", err)
		}
		defer tracelistf.Close()
		scanner := bufio.NewScanner(tracelistf)
		for scanner.Scan() {
			fname := scanner.Text()
			tracef, err := os.Open(fname)
			if err != nil {
				return fmt.Errorf("failed to open trace file: %w", err)
			}
			defer tracef.Close()
			rr, err := raw.NewReader(tracef)
			if err != nil {
				return fmt.Errorf("failed to create Reader: %w", err)
			}
			readers = append(readers, rr)
		}
		if err := scanner.Err(); err != nil {
			return fmt.Errorf("failed to read trace list file: %w", err)
		}
	} else {
		rr, err := raw.NewReader(trc)
		if err != nil {
			return err
		}
		readers = append(readers, rr)
	}

	var tablef *os.File
	if tableFile != "" {
		var err error
		tablef, err = os.Create(tableFile)
		if err != nil {
			return fmt.Errorf("failed to open table file: %w", err)
		}
		defer tablef.Close()
	}

	gs := globalStat{
		hashToString: make(map[stringHash]string),
		globalStacks: make(map[stackHash]*globalStack),
		globalFrames: make(map[frameHash]*globalFrame),
		table:        tablef,
		profKind:     profileSlice,
	}
	growsliceEvents := 0
	for _, rr := range readers {
		var gen *generation
		for {
			ev, err := rr.ReadEvent()
			if err == io.EOF {
				break
			} else if errors.Is(err, io.ErrUnexpectedEOF) {
				// The trace ends in the middle of an event. Process the events
				// read so far instead of rejecting the whole trace.
				break
			} else if err != nil {
				return fmt.Errorf("failed to read event: %w", err)
			}
			switch ev.Ev {
			case go122.EvEventBatch:
				// Args: gen, m, time, size
				id := int(ev.Args[0])
				if gen == nil {
					gen = newGeneration(id)
					break
				}
				if gen.id != id {
					if err := gs.addGeneration(gen); err != nil {
						return err
					}
					if debug > 0 {
						gs.printGenerationStat(gen)
					}
					gen = newGeneration(id)
				}
			case go122.EvGrowslice:
				growsliceEvents++
				if err := gen.readGrowslice(&ev); err != nil {
					return err
				}
			case go122.EvStack:
				if err := gen.readStack(&ev); err != nil {
					return err
				}
			case go122.EvString:
				if err := gen.readString(&ev, &gs); err != nil {
					return err
				}
			}
		}
		// A trace may end without the final EvEndOfGeneration, either because
		// it was truncated or because it ended exactly at an event boundary.
		// Merge that last generation if its stack and string tables are
		// complete. addGeneration already skips stacks without frames, and
		// canMerge rejects a generation whose string table was cut off.
		if gen != nil && len(gen.stacks) > 0 && gen.canMerge() {
			if err := gs.addGeneration(gen); err != nil {
				return err
			}
			if debug > 0 {
				gs.printGenerationStat(gen)
			}
		}
	}
	stacksBeforeFilter := len(gs.globalStacks)
	ok, err := gs.filterStacks()
	if err != nil {
		return err
	}
	if debug > 0 {
		gs.printGlobalStat()
	}
	out := os.Stdout
	if !ok {
		// Emit an empty profile, but explain why: an empty profile without an
		// explanation is easily mistaken for a bug in the tool.
		if growsliceEvents == 0 {
			fmt.Fprintln(os.Stderr, "extra slice profile: no growslice events found; re-run with GODEBUG=tracegrowslice=1")
		} else if stacksBeforeFilter == 0 {
			fmt.Fprintf(os.Stderr, "extra slice profile: found %d growslice events but no stacks with frames and strings\n", growsliceEvents)
		} else {
			fmt.Fprintf(os.Stderr, "extra slice profile: found %d growslice events but not enough data to compute a profile\n", growsliceEvents)
		}
		// Not enough stacks after filtering; emit an empty profile.
		err := gs.emitEmptyProfile(out)
		return err
	}
	for i := uint(0); i <= maxStackDepth; i++ {
		added, err := gs.findBestSolution(i)
		if err != nil {
			return err
		}
		// The profile stores a contiguous prefix of depths, so stop at the
		// first depth without statistics or the first depth greater than
		// the maximum stack depth.
		if !added {
			break
		}
	}
	if len(gs.depthStats) == 0 {
		fmt.Fprintf(os.Stderr, "extra slice profile: found %d growslice events but no stack had enough chains or a profitable prediction\n", growsliceEvents)
	}
	err = gs.validateStatistics()
	if err != nil {
		return err
	}
	err = gs.emitProfile(out)
	return err
}
