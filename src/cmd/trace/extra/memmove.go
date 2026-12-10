// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package extra

import (
	"bufio"
	"errors"
	"fmt"
	"internal/trace/event/go122"
	"internal/trace/raw"
	"io"
	"os"
)

func ProcessExtraMemmoveTrace(trc io.Reader, traceListFile string) error {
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

	gs := globalStat{
		hashToString: make(map[stringHash]string),
		globalStacks: make(map[stackHash]*globalStack),
		globalFrames: make(map[frameHash]*globalFrame),
		profKind:     profileMemmove,
	}
	memmoveEvents := 0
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
			case go122.EvMemmove:
				memmoveEvents++
				if err := gen.readMemmove(&ev); err != nil {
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
		// A trace can end at an event boundary or in the middle of an event.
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
		if memmoveEvents == 0 {
			fmt.Fprintln(os.Stderr, "extra memmove profile: no memmove events found; re-run with GODEBUG=tracememmove=1")
		} else if stacksBeforeFilter == 0 {
			fmt.Fprintf(os.Stderr, "extra memmove profile: found %d memmove events but no stacks with frames and strings\n", memmoveEvents)
		} else {
			fmt.Fprintf(os.Stderr, "extra memmove profile: found %d memmove events but not enough data to compute a profile\n", memmoveEvents)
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
		fmt.Fprintf(os.Stderr, "extra memmove profile: found %d memmove events but no stack had enough chains or a profitable prediction\n", memmoveEvents)
	}
	err = gs.validateStatistics()
	if err != nil {
		return err
	}
	err = gs.emitProfile(out)
	return err
}

// comparison cost
const (
	copy0      = 1
	copy16     = 1
	copy7      = 1
	copy3      = 1
	copy1      = 1
	copy32_128 = 1
	copy_long  = 1
	copy128    = 1
	copy96     = 1
)

func memmoveCallCostArm64(size uintptr) int {
	const minCallCost = 2 // call itself and return
	cost := minCallCost + copy0
	switch {
	case size == 0:
		// already included in cost
	case size == 1:
		cost += copy16 + copy7 + copy3 + copy1
	case size >= 2 && size <= 3:
		cost += copy16 + copy7 + copy3 + copy1
	case size >= 4 && size <= 7:
		cost += copy16 + copy7 + copy3
	case size >= 8 && size <= 16:
		cost += copy16 + copy7
	case size >= 17 && size <= 32:
		cost += copy16 + copy_long + copy32_128
	case size > 32 && size <= 64: // HERE
		cost += copy16 + copy_long + copy32_128 + copy128
	case size >= 65 && size < 96:
		cost += copy16 + copy_long + copy32_128 + copy128 + copy96
	case size >= 96 && size <= 128:
		cost += copy16 + copy_long + copy32_128 + copy128 + copy96
	case size > 128:
		extra := int((size + 63) / 64)
		cost += copy16 + extra
	default:
		//unreachable
	}
	return cost
}
