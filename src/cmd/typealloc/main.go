// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command typealloc reports object and slice backing allocation counts by type across all Ps.
//
// Usage:
//
//	typealloc types.txt typealloc.bin
//
// Capture types.txt from the same GOEXPERIMENT=typealloc build with
// -ldflags=-debugtypes=4. Fetch typealloc.bin from /debug/pprof/typealloc.
// The snapshot contains no build ID, so matching row lengths alone cannot
// establish that the files came from the same build.
// SIZE and SPANCLASS describe a single value of the listed type.
// BYTES sums the bytes requested for objects and slice backings.
package main

import (
	"bufio"
	"cmp"
	"encoding/binary"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("typealloc: ")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: typealloc types.txt typealloc.bin")
	}
	flag.Parse()
	if flag.NArg() != 2 {
		flag.Usage()
		os.Exit(2)
	}
	types, err := os.Open(flag.Arg(0))
	if err != nil {
		log.Fatal(err)
	}
	defer types.Close()
	dump, err := os.Open(flag.Arg(1))
	if err != nil {
		log.Fatal(err)
	}
	defer dump.Close()
	if err := report(os.Stdout, types, dump); err != nil {
		log.Fatal(err)
	}
}

type entry struct {
	index                   int
	hash, name              string
	size, spanClass         string
	count                   uint64
	sliceCount              uint64
	objectBytes, sliceBytes uint64
}

var descriptor = regexp.MustCompile(`^index=([0-9]+) hash=(0x[0-9a-fA-F]{8}) (?:size=([0-9]+) spanclass=(-?[0-9]+)|pointers=(true|false)(?: size=([0-9]+) sizeclass=(-?[0-9]+))?) type:(.+)$`)

func readTypes(r io.Reader) ([]entry, error) {
	entries := []entry{{hash: "-", name: "<unknown>", size: "-", spanClass: "-"}}
	reader := bufio.NewReader(r)
	for lineNo := 1; ; lineNo++ {
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		line = strings.TrimSpace(line)
		// Go build may interleave package headers and other diagnostics.
		if strings.HasPrefix(line, "index=") {
			m := descriptor.FindStringSubmatch(line)
			if m == nil {
				return nil, fmt.Errorf("invalid type descriptor on line %d", lineNo)
			}
			if m[1] != strconv.Itoa(len(entries)) {
				return nil, fmt.Errorf("line %d: expected type index %d, got %s", lineNo, len(entries), m[1])
			}
			e := entry{index: len(entries), hash: m[2], name: m[8], size: "-", spanClass: "-"}
			switch {
			case m[3] != "":
				e.size, e.spanClass = m[3], m[4]
			case m[6] != "":
				e.size = m[6]
				class, err := strconv.ParseInt(m[7], 10, 8)
				if err != nil || class < -1 {
					return nil, fmt.Errorf("invalid size class on line %d", lineNo)
				}
				// Older mappings carry both inputs to runtime.makeSpanClass.
				if e.size == "0" || class == -1 {
					e.spanClass = "-1"
				} else {
					spanClass := class << 1
					if m[5] == "false" {
						spanClass |= 1
					}
					e.spanClass = strconv.FormatInt(spanClass, 10)
				}
			}
			entries = append(entries, e)
		}
		if err == io.EOF {
			break
		}
	}
	if len(entries) == 1 {
		return nil, fmt.Errorf("no -debugtypes=4 descriptors found")
	}
	return entries, nil
}

func readCounts(r io.Reader, entries []entry) (groups int, err error) {
	var ps uint64
	if err := binary.Read(r, binary.LittleEndian, &ps); err != nil {
		return 0, fmt.Errorf("reading P count: %w", err)
	}
	if ps == 0 {
		return 0, fmt.Errorf("empty snapshot: zero Ps")
	}
	var row []uint64
	for p := range ps {
		var n uint64
		if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
			return 0, fmt.Errorf("reading P %d counter count: %w", p, err)
		}
		if p == 0 {
			switch n {
			case uint64(len(entries)), 2 * uint64(len(entries)), 4 * uint64(len(entries)):
				groups = int(n) / len(entries)
			default:
				return 0, fmt.Errorf("P %d has %d counters, expected %d, %d, or %d including index zero", p, n, len(entries), 2*uint64(len(entries)), 4*uint64(len(entries)))
			}
			row = make([]uint64, int(n))
		}
		if n != uint64(len(row)) {
			return 0, fmt.Errorf("P %d has %d counters, expected %d", p, n, len(row))
		}
		if err := binary.Read(r, binary.LittleEndian, row); err != nil {
			return 0, fmt.Errorf("reading P %d counters: %w", p, err)
		}
		for i, count := range row[:len(entries)] {
			e := &entries[i]
			e.count += count
			if e.count < count {
				return 0, fmt.Errorf("allocation count overflow at index %d", i)
			}
			if groups >= 2 {
				sliceCount := row[len(entries)+i]
				e.sliceCount += sliceCount
				if e.sliceCount < sliceCount || e.count+e.sliceCount < e.count {
					return 0, fmt.Errorf("allocation count overflow at index %d", i)
				}
			}
			if groups == 4 {
				objectBytes := row[2*len(entries)+i]
				sliceBytes := row[3*len(entries)+i]
				e.objectBytes += objectBytes
				e.sliceBytes += sliceBytes
				if e.objectBytes < objectBytes || e.sliceBytes < sliceBytes || e.objectBytes+e.sliceBytes < e.objectBytes {
					return 0, fmt.Errorf("allocated byte count overflow at index %d", i)
				}
			}
		}
	}
	var extra [1]byte
	if _, err := io.ReadFull(r, extra[:]); err != io.EOF {
		if err != nil {
			return 0, err
		}
		return 0, fmt.Errorf("trailing data after %d Ps", ps)
	}
	return groups, nil
}

func report(out io.Writer, types, dump io.Reader) error {
	entries, err := readTypes(types)
	if err != nil {
		return err
	}
	groups, err := readCounts(dump, entries)
	if err != nil {
		return err
	}
	// Preserve linker index order for equal counts.
	slices.SortStableFunc(entries, func(a, b entry) int {
		return cmp.Compare(b.count+b.sliceCount, a.count+a.sliceCount)
	})
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprint(w, "ALLOCATIONS\t")
	if groups >= 2 {
		fmt.Fprint(w, "OBJECTS\tSLICE_BACKING\t")
	}
	if groups == 4 {
		fmt.Fprint(w, "BYTES\tOBJECT_BYTES\tSLICE_BACKING_BYTES\t")
	}
	fmt.Fprintln(w, "INDEX\tHASH\tSIZE\tSPANCLASS\tTYPE")
	for _, e := range entries {
		fmt.Fprintf(w, "%d\t", e.count+e.sliceCount)
		if groups >= 2 {
			fmt.Fprintf(w, "%d\t%d\t", e.count, e.sliceCount)
		}
		if groups == 4 {
			fmt.Fprintf(w, "%d\t%d\t%d\t", e.objectBytes+e.sliceBytes, e.objectBytes, e.sliceBytes)
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", e.index, e.hash, e.size, e.spanClass, e.name)
	}
	return w.Flush()
}
