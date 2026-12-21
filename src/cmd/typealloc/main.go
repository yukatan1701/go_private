// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command typealloc reports object and slice backing allocation counts by type across all Ps.
//
// Usage:
//
//	typealloc [-csv=filename.csv] types.txt typealloc.bin
//
// Capture types.txt from the same GOEXPERIMENT=typealloc build with
// -ldflags=-debugtypes=4. Fetch typealloc.bin from /debug/pprof/typealloc.
// The snapshot contains no build ID, so matching row lengths alone cannot
// establish that the files came from the same build.
// SIZE and POINTERS describe a single value of the listed type.
// BYTES sums allocator slot sizes for objects and slice backings. Tiny
// requests count the full slot per request, including when a slot is shared.
// Older snapshots with byte totals may contain requested sizes instead.
package main

import (
	"bufio"
	"cmp"
	"encoding/binary"
	"encoding/csv"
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
	csvPath := flag.String("csv", "", "write the allocation table to a pipe-separated file")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: typealloc [-csv=filename.csv] types.txt typealloc.bin")
		flag.PrintDefaults()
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
	if err := report(os.Stdout, types, dump, *csvPath); err != nil {
		log.Fatal(err)
	}
}

type entry struct {
	index                   int
	hash, name              string
	size, pointers          string
	count                   uint64
	sliceCount              uint64
	objectBytes, sliceBytes uint64
}

var descriptor = regexp.MustCompile(`^index=([0-9]+) hash=(0x[0-9a-fA-F]{8}) size=([0-9]+) pointers=(true|false) type:(.+)$`)

func readTypes(r io.Reader) ([]entry, error) {
	entries := []entry{{hash: "-", name: "<unknown>", size: "-", pointers: "-"}}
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
			entries = append(entries, entry{index: len(entries), hash: m[2], size: m[3], pointers: m[4], name: m[5]})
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

func report(out io.Writer, types, dump io.Reader, csvPath string) (err error) {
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
	var csvWriter *csv.Writer
	if csvPath != "" {
		csvFile, openErr := os.Create(csvPath)
		if openErr != nil {
			return openErr
		}
		defer func() {
			if closeErr := csvFile.Close(); err == nil {
				err = closeErr
			}
		}()
		csvWriter = csv.NewWriter(csvFile)
		csvWriter.Comma = '|'
	}
	writeRow := func(row []string) error {
		if csvWriter != nil {
			if err := csvWriter.Write(row); err != nil {
				return err
			}
		}
		_, err := fmt.Fprintln(w, strings.Join(row, "\t"))
		return err
	}

	header := []string{"ALLOCATIONS"}
	if groups >= 2 {
		header = append(header, "OBJECTS", "SLICE_BACKING")
	}
	if groups == 4 {
		header = append(header, "BYTES", "OBJECT_BYTES", "SLICE_BACKING_BYTES")
	}
	header = append(header, "INDEX", "HASH", "SIZE", "POINTERS", "TYPE")
	if err := writeRow(header); err != nil {
		return err
	}
	row := make([]string, 0, len(header))
	for _, e := range entries {
		row = append(row[:0], strconv.FormatUint(e.count+e.sliceCount, 10))
		if groups >= 2 {
			row = append(row, strconv.FormatUint(e.count, 10), strconv.FormatUint(e.sliceCount, 10))
		}
		if groups == 4 {
			row = append(row, strconv.FormatUint(e.objectBytes+e.sliceBytes, 10),
				strconv.FormatUint(e.objectBytes, 10), strconv.FormatUint(e.sliceBytes, 10))
		}
		row = append(row, strconv.Itoa(e.index), e.hash, e.size, e.pointers, e.name)
		if err := writeRow(row); err != nil {
			return err
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if csvWriter != nil {
		csvWriter.Flush()
		return csvWriter.Error()
	}
	return nil
}
