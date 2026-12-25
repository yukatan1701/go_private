// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const binaryMapping = `index=1 hash=0x12345678 size=4294967296 pointers=true type:main.Large
index=2 hash=0x00000000 size=8 pointers=false type:main.Pair[int, string]
Go type descriptors: 2
`

func binaryTypeFixture() []byte {
	le := binary.LittleEndian
	data := le.AppendUint32(nil, 1)
	data = le.AppendUint32(data, 2)
	for _, e := range []struct {
		index, hash uint32
		size        uint64
		pointers    byte
		name        string
	}{
		{1, 0x12345678, 1 << 32, 1, "main.Large"},
		{2, 0, 8, 0, "main.Pair[int, string]"},
	} {
		data = le.AppendUint32(data, e.index)
		data = le.AppendUint32(data, e.hash)
		data = le.AppendUint64(data, e.size)
		data = append(data, e.pointers)
		data = le.AppendUint32(data, uint32(len(e.name)))
		data = append(data, e.name...)
	}
	return data
}

func TestReadBinaryTypeData(t *testing.T) {
	got, err := readBinaryTypeData(binaryTypeFixture())
	if err != nil {
		t.Fatal(err)
	}
	want, err := readTypes(strings.NewReader(binaryMapping))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	var out bytes.Buffer
	if err := writeTypeList(&out, got); err != nil {
		t.Fatal(err)
	}
	if out.String() != binaryMapping {
		t.Errorf("type list = %q, want %q", out.String(), binaryMapping)
	}
}

func TestInvalidBinaryTypeData(t *testing.T) {
	valid := binaryTypeFixture()
	for _, test := range []struct {
		name string
		edit func([]byte) []byte
	}{
		{"truncated header", func(data []byte) []byte { return data[:7] }},
		{"version", func(data []byte) []byte { data[0] = 2; return data }},
		{"count", func(data []byte) []byte { data[4] = 255; return data }},
		{"index", func(data []byte) []byte { data[8] = 2; return data }},
		{"pointer flag", func(data []byte) []byte { data[24] = 2; return data }},
		{"name length", func(data []byte) []byte { data[25] = 255; return data }},
		{"truncated name", func(data []byte) []byte { return data[:len(data)-1] }},
		{"extra data", func(data []byte) []byte { return append(data, 0) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := readBinaryTypeData(test.edit(bytes.Clone(valid))); err == nil {
				t.Fatal("accepted invalid metadata")
			}
		})
	}
}

// Use a big-endian ELF to verify that the metadata encoding is independent
// of the target's byte order.
func writeBinaryTypeFixture(t *testing.T, path string) {
	t.Helper()
	data := binaryTypeFixture()
	names := []byte("\x00.shstrtab\x00.go.typealloc\x00")
	header := elf.Header64{
		Type:      uint16(elf.ET_EXEC),
		Machine:   uint16(elf.EM_S390),
		Version:   uint32(elf.EV_CURRENT),
		Ehsize:    64,
		Shoff:     64,
		Shentsize: 64,
		Shnum:     3,
		Shstrndx:  1,
	}
	copy(header.Ident[:], elf.ELFMAG)
	header.Ident[elf.EI_CLASS] = byte(elf.ELFCLASS64)
	header.Ident[elf.EI_DATA] = byte(elf.ELFDATA2MSB)
	header.Ident[elf.EI_VERSION] = byte(elf.EV_CURRENT)
	const namesOffset = 4 * 64
	sections := []elf.Section64{
		{},
		{Name: 1, Type: uint32(elf.SHT_STRTAB), Off: namesOffset, Size: uint64(len(names)), Addralign: 1},
		{Name: 11, Type: uint32(elf.SHT_PROGBITS), Off: namesOffset + uint64(len(names)), Size: uint64(len(data)), Addralign: 1},
	}
	var image bytes.Buffer
	if err := binary.Write(&image, binary.BigEndian, header); err != nil {
		t.Fatal(err)
	}
	if err := binary.Write(&image, binary.BigEndian, sections); err != nil {
		t.Fatal(err)
	}
	image.Write(names)
	image.Write(data)
	if err := os.WriteFile(path, image.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestTypeAllocModes(t *testing.T) {
	dir := t.TempDir()
	executable := filepath.Join(dir, "application")
	writeBinaryTypeFixture(t, executable)
	types := filepath.Join(dir, "types.txt")
	if err := os.WriteFile(types, []byte(binaryMapping), 0600); err != nil {
		t.Fatal(err)
	}
	var dump bytes.Buffer
	if err := binary.Write(&dump, binary.LittleEndian, []uint64{1, 3, 0, 2, 1}); err != nil {
		t.Fatal(err)
	}
	stat := filepath.Join(dir, "typealloc.bin")
	if err := os.WriteFile(stat, dump.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing")
	csv := filepath.Join(dir, "ignored.csv")

	var out, diagnostics bytes.Buffer
	if err := run([]string{"-extract=" + executable, "-binary=" + missing, "-typelist=" + missing, "-allocstat=" + missing, "-csv=" + csv}, &out, &diagnostics); err != nil {
		t.Fatal(err)
	}
	if out.String() != binaryMapping || !strings.Contains(diagnostics.String(), "-extract ignores") {
		t.Fatalf("extract output %q, diagnostics %q", out.String(), diagnostics.String())
	}
	if _, err := os.Stat(csv); !os.IsNotExist(err) {
		t.Fatalf("extract created an ignored CSV file: %v", err)
	}

	out.Reset()
	diagnostics.Reset()
	if err := run([]string{"-allocstat=" + stat, "-typelist=" + types}, &out, &diagnostics); err != nil {
		t.Fatal(err)
	}
	want := out.String()
	out.Reset()
	if err := run([]string{"-allocstat=" + stat, "-binary=" + executable, "-typelist=" + missing}, &out, &diagnostics); err != nil {
		t.Fatal(err)
	}
	if out.String() != want || !strings.Contains(diagnostics.String(), "-binary takes precedence") {
		t.Fatalf("binary output %q, diagnostics %q", out.String(), diagnostics.String())
	}
}
