// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command typealloc reports allocation counts by type across all Ps.
//
// Usage:
//
//	typealloc types.txt typealloc.bin
//
// Capture types.txt from the same GOEXPERIMENT=typealloc build with
// -ldflags=-debugtypes=4. Fetch typealloc.bin from /debug/pprof/typealloc.
// The snapshot contains no build ID, so matching row lengths alone cannot
// establish that the files came from the same build.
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
	index      int
	hash, name string
	count      uint64
}

var descriptor = regexp.MustCompile(`^index=([0-9]+) hash=(0x[0-9a-fA-F]{8}) pointers=(true|false)(?: size=[0-9]+ sizeclass=-?[0-9]+)? type:(.+)$`)

func readTypes(r io.Reader) ([]entry, error) {
	entries := []entry{{hash: "-", name: "<unknown>"}}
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
			entries = append(entries, entry{index: len(entries), hash: m[2], name: m[4]})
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

func readCounts(r io.Reader, entries []entry) error {
	var ps uint64
	if err := binary.Read(r, binary.LittleEndian, &ps); err != nil {
		return fmt.Errorf("reading P count: %w", err)
	}
	if ps == 0 {
		return fmt.Errorf("empty snapshot: zero Ps")
	}
	row := make([]uint64, len(entries))
	for p := range ps {
		var n uint64
		if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
			return fmt.Errorf("reading P %d counter count: %w", p, err)
		}
		if n != uint64(len(entries)) {
			return fmt.Errorf("P %d has %d counters, expected %d including index zero", p, n, len(entries))
		}
		if err := binary.Read(r, binary.LittleEndian, row); err != nil {
			return fmt.Errorf("reading P %d counters: %w", p, err)
		}
		for i, count := range row {
			entries[i].count += count
			if entries[i].count < count {
				return fmt.Errorf("allocation count overflow at index %d", i)
			}
		}
	}
	var extra [1]byte
	if _, err := io.ReadFull(r, extra[:]); err != io.EOF {
		if err != nil {
			return err
		}
		return fmt.Errorf("trailing data after %d Ps", ps)
	}
	return nil
}

func report(out io.Writer, types, dump io.Reader) error {
	entries, err := readTypes(types)
	if err != nil {
		return err
	}
	if err := readCounts(dump, entries); err != nil {
		return err
	}
	// Preserve linker index order for equal counts.
	slices.SortStableFunc(entries, func(a, b entry) int {
		return cmp.Compare(b.count, a.count)
	})
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ALLOCATIONS\tINDEX\tHASH\tTYPE")
	for _, e := range entries {
		fmt.Fprintf(w, "%d\t%d\t%s\t%s\n", e.count, e.index, e.hash, e.name)
	}
	return w.Flush()
}
