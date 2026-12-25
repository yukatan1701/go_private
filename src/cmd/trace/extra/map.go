// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package extra

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"internal/trace/event/go122"
	"internal/trace/raw"
	"io"
	"os"
)

type typeInfo struct {
	Name string `json:"name"`
	Size int    `json:"size"`
}

func ProcessExtraMapTrace(trc io.Reader, traceListFile, typesFile string) error {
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

	var types map[uint64]typeInfo
	if typesFile != "" {
		data, err := os.ReadFile(typesFile)
		if err != nil {
			return fmt.Errorf("failed to open JSON types file: %w", err)
		}

		err = json.Unmarshal(data, &types)
		if err != nil {
			return fmt.Errorf("error unmarshalling JSON: %w", err)
		}
	}
	gs := globalStat{
		hashToString: make(map[stringHash]string),
		globalStacks: make(map[stackHash]*globalStack),
		globalFrames: make(map[frameHash]*globalFrame),
		types:        types,
	}
	mapEvents := 0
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
			case go122.EvGrowMap:
				mapEvents++
				if err := gen.readGrowMap(&ev); err != nil {
					return err
				}
			case go122.EvMapAccess:
				mapEvents++
				if err := gen.readMapAccess(&ev); err != nil {
					return err
				}
			case go122.EvMapAssign:
				mapEvents++
				if err := gen.readMapAssign(&ev); err != nil {
					return err
				}
			case go122.EvNewMap:
				mapEvents++
				if err := gen.readNewMap(&ev); err != nil {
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
	if debug > 0 {
		gs.printGlobalStat()
	}
	stacksBeforeFilter := len(gs.globalStacks)
	ok, err := gs.filterStacks()
	if err != nil {
		return err
	}
	out := os.Stdout
	if !ok {
		// Emit an empty profile, but explain why: an empty profile without an
		// explanation is easily mistaken for a bug in the tool.
		if mapEvents == 0 {
			fmt.Fprintln(os.Stderr, "extra slice profile: no map events found; re-run with GODEBUG=tracemap=1")
		} else if stacksBeforeFilter == 0 {
			fmt.Fprintf(os.Stderr, "extra slice profile: found %d map events but no stacks with frames and strings\n", mapEvents)
		} else {
			fmt.Fprintf(os.Stderr, "extra slice profile: found %d map events but not enough data to compute a profile\n", mapEvents)
		}
		// Not enough stacks after filtering; emit an empty profile.
		err := emitEmptyProfile(out, profileMap)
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
		fmt.Fprintf(os.Stderr, "extra slice profile: found %d map events but no stack had enough chains or a profitable prediction\n", mapEvents)
	}
	err = gs.validateStatistics()
	if err != nil {
		return err
	}
	err = gs.emitProfile(out, profileMap)
	return err
}
