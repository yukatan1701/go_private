// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ld

import (
	"bytes"
	"debug/elf"
	"internal/testenv"
	"os"
	"path/filepath"
	"testing"
)

func TestAppendTypeAllocSection(t *testing.T) {
	exe := testenv.Executable(t)
	original, err := elf.Open(exe)
	if err != nil {
		t.Skip("test executable is not ELF:", err)
	}
	defer original.Close()

	file, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "output")
	if err := os.WriteFile(path, file, 0700); err != nil {
		t.Fatal(err)
	}

	data := []byte{1, 0, 0, 0, 0, 0, 0, 0}
	if err := appendTypeAllocSection(path, data); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	result, err := elf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer result.Close()
	section := result.Section(typeAllocSectionName)
	if section == nil {
		t.Fatal("missing type allocation section")
	}
	if section.Flags != 0 || section.Addr != 0 || section.Type != elf.SHT_PROGBITS || section.Offset+section.Size != uint64(st.Size()) {
		t.Fatalf("unexpected type allocation section: %+v", section.SectionHeader)
	}
	got, err := section.Data()
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("section contents = %x, err = %v, want %x", got, err, data)
	}

	if len(result.Progs) != len(original.Progs) || len(result.Sections) != len(original.Sections)+1 || result.Entry != original.Entry {
		t.Fatal("original ELF layout changed")
	}
	for i, prog := range result.Progs {
		if prog.ProgHeader != original.Progs[i].ProgHeader {
			t.Fatalf("program header %d changed", i)
		}
		if prog.Type == elf.PT_LOAD && prog.Filesz != 0 {
			loadEnd := prog.Off + prog.Filesz
			if prog.Align > 1 {
				loadEnd = (loadEnd + prog.Align - 1) &^ (prog.Align - 1)
			}
			if loadEnd > section.Offset {
				t.Fatalf("type allocation section overlaps loadable segment %d", i)
			}
		}
	}
	for i, old := range original.Sections {
		if old.Name == ".shstrtab" || i == 0 {
			continue
		}
		if old.SectionHeader != result.Sections[i].SectionHeader {
			t.Fatalf("section header %q changed", old.Name)
		}
	}
}
