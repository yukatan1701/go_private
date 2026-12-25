// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/csv"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const mapping = `# sample
index=1 hash=0x12345678 size=8 pointers=false type:struct { A int }
index=2 hash=0x12345678 size=8 pointers=true type:*main.T
index=3 hash=0x00000000 size=8 pointers=false type:int
Go type descriptors: 3
`

func TestReport(t *testing.T) {
	var dump, out bytes.Buffer
	words := []uint64{2, 4, 1, 5, 3, 0, 4, 4, 0, 7, 0}
	if err := binary.Write(&dump, binary.LittleEndian, words); err != nil {
		t.Fatal(err)
	}
	if err := reportText(&out, strings.NewReader(mapping), &dump, ""); err != nil {
		t.Fatal(err)
	}
	want := []string{"ALLOCATIONS INDEX HASH SIZE POINTERS TYPE", "10 2 0x12345678 8 true *main.T", "5 0 - - - <unknown>", "5 1 0x12345678 8 false struct { A int }", "0 3 0x00000000 8 false int"}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != len(want) {
		t.Fatal(out.String())
	}
	for i, line := range lines {
		if got := strings.Join(strings.Fields(line), " "); got != want[i] {
			t.Errorf("got %q, want %q", got, want[i])
		}
	}
}

func TestInvalidSnapshot(t *testing.T) {
	for _, words := range [][]uint64{
		{0}, {1, 3, 1, 2, 3}, {1, 4, 1}, {1, 4, 1, 2, 3, 4, 5},
		{2, 8, 0, 0, 0, 0, 0, 0, 0, 0, 4, 0, 0, 0, 0},
		{1, 8, ^uint64(0), 0, 0, 0, 1, 0, 0, 0},
		{2, 4, ^uint64(0), 0, 0, 0, 4, 1, 0, 0, 0},
	} {
		var dump bytes.Buffer
		if err := binary.Write(&dump, binary.LittleEndian, words); err != nil {
			t.Fatal(err)
		}
		if err := reportText(io.Discard, strings.NewReader(mapping), &dump, ""); err == nil {
			t.Errorf("accepted invalid snapshot %v", words)
		}
	}
}

func TestReportSliceBacking(t *testing.T) {
	var dump, out bytes.Buffer
	words := []uint64{2,
		8, 0, 5, 3, 0, 1, 1, 9, 0,
		8, 1, 0, 7, 0, 3, 1, 0, 0,
	}
	if err := binary.Write(&dump, binary.LittleEndian, words); err != nil {
		t.Fatal(err)
	}
	if err := reportText(&out, strings.NewReader(mapping), &dump, ""); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"ALLOCATIONS OBJECTS SLICE_BACKING INDEX HASH SIZE POINTERS TYPE",
		"19 10 9 2 0x12345678 8 true *main.T",
		"7 5 2 1 0x12345678 8 false struct { A int }",
		"5 1 4 0 - - - <unknown>",
		"0 0 0 3 0x00000000 8 false int",
	}
	got := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(got) != len(want) {
		t.Fatal(out.String())
	}
	for i, line := range got {
		if got := strings.Join(strings.Fields(line), " "); got != want[i] {
			t.Errorf("got %q, want %q", got, want[i])
		}
	}
}

func TestReportAllocatedBytes(t *testing.T) {
	var dump, out bytes.Buffer
	words := []uint64{2,
		16, 0, 1, 0, 0, 0, 2, 0, 0, 0, 8, 0, 0, 0, 72, 0, 0,
		16, 0, 2, 0, 0, 0, 1, 0, 0, 0, 16, 0, 0, 0, 40, 0, 0,
	}
	if err := binary.Write(&dump, binary.LittleEndian, words); err != nil {
		t.Fatal(err)
	}
	if err := reportText(&out, strings.NewReader(mapping), &dump, ""); err != nil {
		t.Fatal(err)
	}
	header, rest, _ := strings.Cut(out.String(), "\n")
	if got := strings.Join(strings.Fields(header), " "); got != "ALLOCATIONS OBJECTS SLICE_BACKING BYTES OBJECT_BYTES SLICE_BACKING_BYTES INDEX HASH SIZE POINTERS TYPE" {
		t.Errorf("unexpected header %q", got)
	}
	line, _, _ := strings.Cut(rest, "\n")
	if got := strings.Join(strings.Fields(line), " "); got != "6 3 3 136 24 112 1 0x12345678 8 false struct { A int }" {
		t.Errorf("unexpected report row %q", got)
	}
}

func TestReportCSV(t *testing.T) {
	const types = `index=1 hash=0x12345678 size=8 pointers=false type:main.Pair[int, string]
index=2 hash=0x00000000 size=8 pointers=false type:struct { A int "tag|value" }
`
	var dump bytes.Buffer
	words := []uint64{1, 12, 0, 1, 3, 0, 2, 0, 0, 8, 24, 0, 32, 0}
	if err := binary.Write(&dump, binary.LittleEndian, words); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "allocations.csv")
	if err := reportText(io.Discard, strings.NewReader(types), &dump, path); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	reader := csv.NewReader(f)
	reader.Comma = '|'
	got, err := reader.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"ALLOCATIONS", "OBJECTS", "SLICE_BACKING", "BYTES", "OBJECT_BYTES", "SLICE_BACKING_BYTES", "INDEX", "HASH", "SIZE", "POINTERS", "TYPE"},
		{"3", "1", "2", "40", "8", "32", "1", "0x12345678", "8", "false", "main.Pair[int, string]"},
		{"3", "3", "0", "24", "24", "0", "2", "0x00000000", "8", "false", `struct { A int "tag|value" }`},
		{"0", "0", "0", "0", "0", "0", "0", "-", "-", "-", "<unknown>"},
	}
	if !slices.EqualFunc(got, want, slices.Equal[[]string]) {
		t.Errorf("CSV rows = %q, want %q", got, want)
	}
}

func reportText(out io.Writer, types, dump io.Reader, csvPath string) error {
	entries, err := readTypes(types)
	if err != nil {
		return err
	}
	return report(out, entries, dump, csvPath)
}
