// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ld

import (
	"debug/elf"
	"encoding/binary"
	"fmt"
	"math"
	"os"
)

const typeAllocSectionName = ".go.typealloc"

// The section starts with a little-endian uint32 format version (1) and a
// uint32 type count. Each record contains index (uint32), hash (uint32),
// size (uint64), pointer presence (byte), name length (uint32), then the
// raw name bytes, without the linker symbol's "type:" prefix.
func (ctxt *Link) appendTypeAllocMetadata(index, hash uint32, size uint64, pointers bool, name string) {
	data := ctxt.typeAllocMetadata
	data = binary.LittleEndian.AppendUint32(data, index)
	data = binary.LittleEndian.AppendUint32(data, hash)
	data = binary.LittleEndian.AppendUint64(data, size)
	if pointers {
		data = append(data, 1)
	} else {
		data = append(data, 0)
	}
	data = binary.LittleEndian.AppendUint32(data, uint32(len(name)))
	ctxt.typeAllocMetadata = append(data, name...)
}

// appendTypeAllocSection runs after the final link, including any external
// linker. Append a new section string table, a copy of the section headers,
// and the metadata itself. Only the ELF header is updated in place. The
// original program headers, segment contents, and other section offsets
// remain untouched.
func appendTypeAllocSection(path string, data []byte) (err error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
	}()

	ef, err := elf.NewFile(f)
	if err != nil {
		return err
	}
	if len(ef.Sections) == 0 {
		return fmt.Errorf("ELF output has no section table")
	}
	if ef.Section(typeAllocSectionName) != nil {
		return fmt.Errorf("ELF output already contains %s", typeAllocSectionName)
	}

	// ELF32 and ELF64 have different offsets and widths for these fields.
	// All other bytes of the existing headers are copied as-is.
	type layout struct {
		headerSize, sectionSize, wordSize                 int
		shoff, shentsize, shnum, shstrndx                 int
		sectionOff, sectionLen, sectionLink, sectionAlign int
	}
	var l layout
	switch ef.Class {
	case elf.ELFCLASS32:
		l = layout{
			headerSize: 52, sectionSize: 40, wordSize: 4,
			shoff: 32, shentsize: 46, shnum: 48, shstrndx: 50,
			sectionOff: 16, sectionLen: 20, sectionLink: 24, sectionAlign: 32,
		}
	case elf.ELFCLASS64:
		l = layout{
			headerSize: 64, sectionSize: 64, wordSize: 8,
			shoff: 40, shentsize: 58, shnum: 60, shstrndx: 62,
			sectionOff: 24, sectionLen: 32, sectionLink: 40, sectionAlign: 48,
		}
	default:
		return fmt.Errorf("unsupported ELF class %v", ef.Class)
	}
	order := ef.ByteOrder
	readWord := func(b []byte) uint64 {
		if l.wordSize == 4 {
			return uint64(order.Uint32(b))
		}
		return order.Uint64(b)
	}
	putWord := func(b []byte, v uint64) {
		if l.wordSize == 4 {
			order.PutUint32(b, uint32(v))
		} else {
			order.PutUint64(b, v)
		}
	}

	header := make([]byte, l.headerSize)
	if _, err := f.ReadAt(header, 0); err != nil {
		return err
	}
	entrySize := int(order.Uint16(header[l.shentsize:]))
	if entrySize < l.sectionSize {
		return fmt.Errorf("invalid ELF section header size %d", entrySize)
	}
	count := len(ef.Sections)
	headers := make([]byte, (count+1)*entrySize)
	if _, err := f.ReadAt(headers[:count*entrySize], int64(readWord(header[l.shoff:]))); err != nil {
		return err
	}

	strIndex := int(order.Uint16(header[l.shstrndx:]))
	if strIndex == int(elf.SHN_XINDEX) {
		strIndex = int(order.Uint32(headers[l.sectionLink:]))
	}
	if strIndex <= 0 || strIndex >= count {
		return fmt.Errorf("invalid ELF section name table index %d", strIndex)
	}
	names, err := ef.Sections[strIndex].Data()
	if err != nil {
		return err
	}
	if uint64(len(names)) > math.MaxUint32-uint64(len(typeAllocSectionName)+1) {
		return fmt.Errorf("ELF section name table too large")
	}
	nameOffset := uint32(len(names))
	names = append(names, typeAllocSectionName...)
	names = append(names, 0)

	fi, err := f.Stat()
	if err != nil {
		return err
	}
	namesOff := uint64(fi.Size())
	align := uint64(l.wordSize)
	headersOff := (namesOff + uint64(len(names)) + align - 1) &^ (align - 1)
	dataOff := headersOff + uint64(len(headers))
	// Even a load segment's final partial page must not share the
	// metadata payload. ELF segment alignment is a power of two.
	for _, prog := range ef.Progs {
		if prog.Type != elf.PT_LOAD || prog.Filesz == 0 || prog.Align <= 1 {
			continue
		}
		loadEnd := (prog.Off + prog.Filesz + prog.Align - 1) &^ (prog.Align - 1)
		dataOff = max(dataOff, loadEnd)
	}
	end := dataOff + uint64(len(data))
	if end > math.MaxInt64 || l.wordSize == 4 && end > math.MaxUint32 {
		return fmt.Errorf("type allocation metadata exceeds ELF file offset limit")
	}

	// Redirect .shstrtab to the appended name table.
	strHeader := headers[strIndex*entrySize:]
	putWord(strHeader[l.sectionOff:], namesOff)
	putWord(strHeader[l.sectionLen:], uint64(len(names)))

	// New section is deliberately non-allocatable, with zero virtual address
	// and no program header entry.
	newHeader := headers[count*entrySize:]
	order.PutUint32(newHeader, nameOffset)
	order.PutUint32(newHeader[4:], uint32(elf.SHT_PROGBITS))
	putWord(newHeader[l.sectionOff:], dataOff)
	putWord(newHeader[l.sectionLen:], uint64(len(data)))
	putWord(newHeader[l.sectionAlign:], 1)

	// Preserve section indices and support ELF's extended section count.
	count++
	putWord(header[l.shoff:], headersOff)
	if count >= int(elf.SHN_LORESERVE) {
		order.PutUint16(header[l.shnum:], 0)
		putWord(headers[l.sectionLen:], uint64(count))
	} else {
		order.PutUint16(header[l.shnum:], uint16(count))
	}

	if _, err := f.WriteAt(names, int64(namesOff)); err != nil {
		return err
	}
	if _, err := f.WriteAt(headers, int64(headersOff)); err != nil {
		return err
	}
	if _, err := f.WriteAt(data, int64(dataOff)); err != nil {
		return err
	}
	_, err = f.WriteAt(header, 0)
	return err
}
