// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"debug/elf"
	"encoding/binary"
	"fmt"
	"io"
	"strconv"
)

const typeAllocSectionName = ".go.typealloc"

func readBinaryTypes(path string) ([]entry, error) {
	f, err := elf.Open(path)
	if err != nil {
		return nil, fmt.Errorf("opening ELF binary %q: %w", path, err)
	}
	defer f.Close()
	section := f.Section(typeAllocSectionName)
	if section == nil {
		return nil, fmt.Errorf("%q has no %s section", path, typeAllocSectionName)
	}
	data, err := section.Data()
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", typeAllocSectionName, err)
	}
	entries, err := readBinaryTypeData(data)
	if err != nil {
		return nil, fmt.Errorf("reading %s in %q: %w", typeAllocSectionName, path, err)
	}
	return entries, nil
}

// The metadata is always little-endian, independently of the ELF byte order.
// It starts with a uint32 version and uint32 type count. Each record contains
// a uint32 index and hash, uint64 size, byte pointer flag, uint32 name length,
// and the name bytes.
func readBinaryTypeData(data []byte) ([]entry, error) {
	const recordSize = 21
	if len(data) < 8 {
		return nil, fmt.Errorf("truncated metadata header")
	}
	order := binary.LittleEndian
	version := order.Uint32(data)
	if version != 1 {
		return nil, fmt.Errorf("unsupported metadata version %d", version)
	}
	count := order.Uint32(data[4:])
	data = data[8:]
	if count == 0 || uint64(count) > uint64(len(data)/recordSize) {
		return nil, fmt.Errorf("invalid type count %d", count)
	}

	entries := make([]entry, 1, int(count)+1)
	entries[0] = unknownEntry
	for range count {
		if len(data) < recordSize {
			return nil, fmt.Errorf("truncated descriptor at index %d", len(entries))
		}
		index := order.Uint32(data)
		if uint64(index) != uint64(len(entries)) {
			return nil, fmt.Errorf("expected type index %d, got %d", len(entries), index)
		}
		hash := order.Uint32(data[4:])
		size := order.Uint64(data[8:])
		pointers := data[16]
		if pointers > 1 {
			return nil, fmt.Errorf("invalid pointer flag %d at index %d", pointers, index)
		}
		nameLength := order.Uint32(data[17:])
		data = data[recordSize:]
		if nameLength == 0 || uint64(nameLength) > uint64(len(data)) {
			return nil, fmt.Errorf("invalid name length %d at index %d", nameLength, index)
		}
		entries = append(entries, entry{
			index:    int(index),
			hash:     fmt.Sprintf("0x%08x", hash),
			size:     strconv.FormatUint(size, 10),
			pointers: strconv.FormatBool(pointers != 0),
			name:     string(data[:nameLength]),
		})
		data = data[nameLength:]
	}
	if len(data) != 0 {
		return nil, fmt.Errorf("trailing data after %d descriptors", count)
	}
	return entries, nil
}

func writeTypeList(out io.Writer, entries []entry) error {
	for _, e := range entries[1:] {
		if _, err := fmt.Fprintf(out, "index=%d hash=%s size=%s pointers=%s type:%s\n", e.index, e.hash, e.size, e.pointers, e.name); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(out, "Go type descriptors: %d\n", len(entries)-1)
	return err
}
