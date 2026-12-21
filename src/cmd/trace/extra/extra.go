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
	"regexp"
	"strconv"
	"strings"
)

func ProcessExtraTrace(trc io.Reader, traceListFile string, depth int, typeNamesFile string) error {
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

	typeHashToName := make(map[typeHash]string)
	if typeNamesFile != "" {
		typenamesf, err := os.Open(typeNamesFile)
		if err != nil {
			return fmt.Errorf("failed to open type names file: %w", err)
		}
		defer typenamesf.Close()
		if err := readTypeNames(typenamesf, typeHashToName); err != nil {
			return err
		}
	}

	gs := globalStat{
		hashToString: make(map[stringHash]string),
		globalStacks: make(map[stackHash]*globalStack),
		globalFrames: make(map[frameHash]*globalFrame),
		types:        make(map[typeHash]*globalTypeAllocInfo),
	}
	typeAllocEvents := 0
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
					gen = newGeneration(id)
				}
			case go122.EvTypeAllocObject:
				typeAllocEvents++
				if err := gen.readTypeAllocObject(&ev); err != nil {
					return err
				}
			case go122.EvStack:
				if err := gen.readStack(&ev, depth); err != nil {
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
		// Merge the last generation if the stacks we read have their strings.
		// Allocations whose stack records are missing still contribute counts
		// by size.
		if gen != nil && len(gen.stacks) > 0 && gen.canMerge() {
			if err := gs.addGeneration(gen); err != nil {
				return err
			}
		}
	}
	gs.printGlobalStat(typeHashToName)
	return nil
}

var typeDescriptor = regexp.MustCompile(`^index=[0-9]+ hash=(0x[0-9a-fA-F]{8}) size=[0-9]+ pointers=(?:true|false) type:(.+)$`)

func readTypeNames(r io.Reader, typeHashToName map[typeHash]string) error {
	reader := bufio.NewReader(r)
	for lineNo := 1; ; lineNo++ {
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return fmt.Errorf("failed to read type names file: %w", err)
		}
		line = strings.TrimSpace(line)
		// The linker output may be interleaved with other build diagnostics.
		if strings.HasPrefix(line, "index=") {
			m := typeDescriptor.FindStringSubmatch(line)
			if m == nil {
				return fmt.Errorf("invalid type descriptor on line %d", lineNo)
			}
			hash, err := strconv.ParseUint(m[1], 0, 32)
			if err != nil {
				return fmt.Errorf("invalid type hash on line %d: %w", lineNo, err)
			}
			key, name := typeHash(hash), m[2]
			if previous, ok := typeHashToName[key]; ok && previous != name {
				name = "<ambiguous>"
			}
			typeHashToName[key] = name
		}
		if err == io.EOF {
			return nil
		}
	}
}
