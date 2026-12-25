// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command typealloc reports object and slice backing allocation counts by type across all Ps.
//
// Usage:
//
//	typealloc -extract=./application
//	typealloc -allocstat=typealloc.bin -binary=./application [-csv=filename.csv]
//	typealloc -allocstat=typealloc.bin -typelist=types.txt [-csv=filename.csv]
//
// Capture types.txt from the same GOEXPERIMENT=typealloc build with
// -ldflags=-debugtypes=4. Fetch typealloc.bin from /debug/pprof/typealloc.
// The snapshot contains no build ID, so matching row lengths alone cannot
// establish that the files came from the same build.
// SIZE and POINTERS describe a single value of the listed type.
// BYTES sums allocator slot sizes for objects and slice backings. Tiny
// allocations contribute their requested sizes. Older snapshots may account
// for bytes differently.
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
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil && err != flag.ErrHelp {
		log.Fatal(err)
	}
}

func run(args []string, out, diagnostics io.Writer) error {
	flags := flag.NewFlagSet("typealloc", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	extract := flags.String("extract", "", "extract type metadata from an ELF binary")
	allocstat := flags.String("allocstat", "", "read runtime allocation statistics from a file")
	binaryPath := flags.String("binary", "", "read type metadata from an ELF binary")
	typeList := flags.String("typelist", "", "read type metadata from a -debugtypes=4 text file")
	csvPath := flags.String("csv", "", "write the allocation table to a pipe-separated file")
	flags.Usage = func() {
		fmt.Fprintln(diagnostics, "usage: typealloc -extract=./application")
		fmt.Fprintln(diagnostics, "       typealloc -allocstat=typealloc.bin -binary=./application [-csv=filename.csv]")
		fmt.Fprintln(diagnostics, "       typealloc -allocstat=typealloc.bin -typelist=types.txt [-csv=filename.csv]")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}

	if *extract != "" {
		var ignored []string
		flags.Visit(func(f *flag.Flag) {
			if f.Name != "extract" {
				ignored = append(ignored, "-"+f.Name)
			}
		})
		if flags.NArg() != 0 {
			ignored = append(ignored, "positional arguments")
		}
		if len(ignored) != 0 {
			fmt.Fprintf(diagnostics, "typealloc: warning: -extract ignores %s\n", strings.Join(ignored, ", "))
		}
		entries, err := readBinaryTypes(*extract)
		if err != nil {
			return err
		}
		return writeTypeList(out, entries)
	}

	// Preserve the original invocation with two positional filenames.
	if flags.NArg() == 2 && *allocstat == "" && *binaryPath == "" && *typeList == "" {
		*typeList, *allocstat = flags.Arg(0), flags.Arg(1)
	} else if flags.NArg() != 0 {
		flags.Usage()
		return fmt.Errorf("unexpected positional arguments")
	}
	if *allocstat == "" || *binaryPath == "" && *typeList == "" {
		flags.Usage()
		return fmt.Errorf("-allocstat and either -binary or -typelist are required")
	}

	var entries []entry
	var err error
	if *binaryPath != "" {
		if *typeList != "" {
			fmt.Fprintln(diagnostics, "typealloc: warning: -binary takes precedence over -typelist; ignoring -typelist")
		}
		entries, err = readBinaryTypes(*binaryPath)
	} else {
		types, err := os.Open(*typeList)
		if err != nil {
			return err
		}
		defer types.Close()
		entries, err = readTypes(types)
		if err != nil {
			return err
		}
	}
	if err != nil {
		return err
	}

	dump, err := os.Open(*allocstat)
	if err != nil {
		return err
	}
	defer dump.Close()
	return report(out, entries, dump, *csvPath)
}

type entry struct {
	index                   int
	hash, name              string
	size, pointers          string
	count                   uint64
	sliceCount              uint64
	objectBytes, sliceBytes uint64
}

var unknownEntry = entry{hash: "-", name: "<unknown>", size: "-", pointers: "-"}

var descriptor = regexp.MustCompile(`^index=([0-9]+) hash=(0x[0-9a-fA-F]{8}) size=([0-9]+) pointers=(true|false) type:(.+)$`)

func readTypes(r io.Reader) ([]entry, error) {
	entries := []entry{unknownEntry}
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

func report(out io.Writer, entries []entry, dump io.Reader, csvPath string) (err error) {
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
