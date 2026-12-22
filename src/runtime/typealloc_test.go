// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.typealloc

package runtime_test

import (
	"internal/abi"
	"internal/bytealg"
	"reflect"
	"runtime"
	"testing"
	"unsafe"
)

func TestTypeAlloc(t *testing.T) {
	type tiny byte
	type noscan [32]byte
	type small *int
	type header [512]*int
	type large [65536]byte

	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(2))
	types := []reflect.Type{
		reflect.TypeFor[tiny](), reflect.TypeFor[noscan](), reflect.TypeFor[small](),
		reflect.TypeFor[header](), reflect.TypeFor[large](),
	}
	seen := make(map[uint32]bool)
	for _, typ := range types {
		index := runtime.TypeAllocIndex((*abi.Type)(reflect.ValueOf(typ).UnsafePointer()))
		if index == 0 || seen[index] {
			t.Fatalf("invalid or duplicate index %d for %v", index, typ)
		}
		seen[index] = true
		before := runtime.TypeAllocTotal(index)
		for range 10 {
			reflect.New(typ)
		}
		runtime.GOMAXPROCS(1)
		if got := runtime.TypeAllocTotal(index) - before; got != 10 {
			t.Errorf("%v: counted %d allocations, want 10", typ, got)
		}
		runtime.GOMAXPROCS(2)
	}
}

func TestTypeAllocUnknown(t *testing.T) {
	if runtime.TypeAllocIndex(nil) != 0 {
		t.Fatal("nil type has a nonzero index")
	}
	// Reflection can copy a descriptor, including its nonzero static index.
	copied := *abi.TypeFor[int]()
	if copied.Index[0] == 0 || runtime.TypeAllocIndex(&copied) != 0 {
		t.Fatal("a copied descriptor must use the unknown bucket")
	}
}

var typeAllocStringSink string

func TestTypeAllocString(t *testing.T) {
	index := runtime.TypeAllocIndex(abi.TypeFor[string]())
	if index == 0 {
		t.Fatal("string has no type allocation index")
	}

	bytes := make([]byte, 65536)
	runes := []rune{'a', 'β'}
	for _, test := range []struct {
		name string
		run  func()
		want uint64
	}{
		{"empty conversion", func() { typeAllocStringSink = string(bytes[:0]) }, 0},
		{"single-byte conversion", func() { typeAllocStringSink = string(bytes[:1]) }, 0},
		{"tiny conversion", func() { typeAllocStringSink = string(bytes[:2]) }, 1},
		{"small conversion", func() { typeAllocStringSink = string(bytes[:128]) }, 1},
		{"large conversion", func() { typeAllocStringSink = string(bytes) }, 1},
		{"rune conversion", func() { typeAllocStringSink = string(runes) }, 1},
		{"concatenation", func() { typeAllocStringSink += "suffix" }, 1},
		{"substring", func() { typeAllocStringSink = typeAllocStringSink[1:] }, 0},
		{"stack conversion", func() {
			if s := string(bytes[:2]); s[0] != bytes[0] {
				panic("unexpected string contents")
			}
		}, 0},
	} {
		before := runtime.TypeAllocTotal(index)
		test.run()
		if got := runtime.TypeAllocTotal(index) - before; got != test.want {
			t.Errorf("%s: counted %d allocations, want %d", test.name, got, test.want)
		}
	}
}

type typeAllocSliceElem int

var typeAllocSliceSink []typeAllocSliceElem

func TestTypeAllocPointerFreeSlice(t *testing.T) {
	index := runtime.TypeAllocIndex(abi.TypeFor[typeAllocSliceElem]())
	if index == 0 {
		t.Fatal("slice element has no type allocation index")
	}

	src := []typeAllocSliceElem{1, 2}
	for _, test := range []struct {
		name string
		run  func()
	}{
		{"growth", func() {
			typeAllocSliceSink = append(src[:2:2], 3)
		}},
		{"make and copy with tail", func() {
			dst := make([]typeAllocSliceElem, len(src)+1)
			copy(dst, src)
			typeAllocSliceSink = dst
		}},
		{"make and copy of equal length", func() {
			dst := make([]typeAllocSliceElem, len(src))
			copy(dst, src)
			typeAllocSliceSink = dst
		}},
	} {
		before := runtime.TypeAllocSliceTotal(index)
		test.run()
		if got := runtime.TypeAllocSliceTotal(index) - before; got != 1 {
			t.Errorf("%s: counted %d allocations, want 1", test.name, got)
		}
	}
}

var (
	typeAllocByteSink []byte
	typeAllocRuneSink []rune
)

func TestTypeAllocByteAndRuneBuffers(t *testing.T) {
	byteIndex := runtime.TypeAllocIndex(abi.TypeFor[byte]())
	runeIndex := runtime.TypeAllocIndex(abi.TypeFor[rune]())
	if byteIndex == 0 || runeIndex == 0 || byteIndex == runeIndex {
		t.Fatalf("invalid byte and rune indices: %d and %d", byteIndex, runeIndex)
	}

	src := [...]byte{'a', 0xce, 0xb2}
	s := string(src[:])
	for _, test := range []struct {
		name  string
		index uint32
		run   func()
	}{
		{"string to bytes", byteIndex, func() { typeAllocByteSink = []byte(s) }},
		{"string to runes", runeIndex, func() { typeAllocRuneSink = []rune(s) }},
		{"GoBytes", byteIndex, func() { typeAllocByteSink = runtime.TypeAllocGoBytes(&src[0], len(src)) }},
		{"MakeNoZero", byteIndex, func() { typeAllocByteSink = bytealg.MakeNoZero(128) }},
	} {
		before := runtime.TypeAllocSliceTotal(test.index)
		test.run()
		if got := runtime.TypeAllocSliceTotal(test.index) - before; got != 1 {
			t.Errorf("%s: counted %d allocations, want 1", test.name, got)
		}
	}
}

var typeAllocChanSink any

func TestTypeAllocChannel(t *testing.T) {
	type scalar int
	type pointer *int

	hchanIndex := runtime.TypeAllocHchanIndex()
	scalarIndex := runtime.TypeAllocIndex(abi.TypeFor[scalar]())
	pointerIndex := runtime.TypeAllocIndex(abi.TypeFor[pointer]())
	if hchanIndex == 0 || scalarIndex == 0 || pointerIndex == 0 {
		t.Fatal("missing channel or element type allocation index")
	}

	for _, test := range []struct {
		name     string
		run      func()
		elem     uint32
		wantElem uint64
	}{
		{"unbuffered", func() { typeAllocChanSink = make(chan pointer) }, pointerIndex, 0},
		{"zero-sized elements", func() { typeAllocChanSink = make(chan struct{}, 10) }, 0, 0},
		{"coallocated buffer", func() { typeAllocChanSink = make(chan scalar, 10) }, scalarIndex, 0},
		{"large coallocated buffer", func() { typeAllocChanSink = make(chan scalar, 65536) }, scalarIndex, 0},
		{"separate buffer", func() { typeAllocChanSink = make(chan pointer, 10) }, pointerIndex, 1},
	} {
		before := runtime.TypeAllocTotal(hchanIndex)
		beforeElem := runtime.TypeAllocTotal(test.elem)
		test.run()
		if got := runtime.TypeAllocTotal(hchanIndex) - before; got != 1 {
			t.Errorf("%s: counted %d channel allocations, want 1", test.name, got)
		}
		if test.elem != 0 {
			if got := runtime.TypeAllocTotal(test.elem) - beforeElem; got != test.wantElem {
				t.Errorf("%s: counted %d element allocations, want %d", test.name, got, test.wantElem)
			}
		}
	}
}

func TestTypeAllocInterfaceCaches(t *testing.T) {
	assertIndex := runtime.TypeAllocIndex(abi.TypeFor[abi.TypeAssertCache]())
	switchIndex := runtime.TypeAllocIndex(abi.TypeFor[abi.InterfaceSwitchCache]())
	if assertIndex == 0 || switchIndex == 0 || assertIndex == switchIndex {
		t.Fatalf("invalid interface cache indices: %d and %d", assertIndex, switchIndex)
	}

	// Build directly because the runtime only updates these caches on
	// sampled misses, and some architectures disable the caches.
	before := runtime.TypeAllocTotal(assertIndex)
	runtime.TypeAllocBuildTypeAssertCache()
	if got := runtime.TypeAllocTotal(assertIndex) - before; got != 1 {
		t.Errorf("type assertion cache: counted %d allocations, want 1", got)
	}

	before = runtime.TypeAllocTotal(switchIndex)
	runtime.TypeAllocBuildInterfaceSwitchCache()
	if got := runtime.TypeAllocTotal(switchIndex) - before; got != 1 {
		t.Errorf("interface switch cache: counted %d allocations, want 1", got)
	}
}

func TestTypeAllocItabTable(t *testing.T) {
	index := runtime.TypeAllocItabTableIndex()
	if index == 0 {
		t.Fatal("itab table has no type allocation index")
	}

	// The global itab table can grow during the same interval.
	const requests = 10
	before := runtime.TypeAllocTotal(index)
	for range requests {
		runtime.TypeAllocNewItabTable()
	}
	if got := runtime.TypeAllocTotal(index) - before; got < requests {
		t.Errorf("itab table: counted %d allocations, want at least %d", got, requests)
	}
}

//go:noinline
func typeAllocSliceLiteral[T any](v T) []T {
	return []T{v}
}

func TestTypeAllocObjectAndSlice(t *testing.T) {
	type elem struct{ p *int }
	index := runtime.TypeAllocIndex(abi.TypeFor[elem]())
	headerIndex := runtime.TypeAllocIndex(abi.TypeFor[[]elem]())
	if index == 0 || headerIndex == 0 || index == headerIndex {
		t.Fatalf("invalid element and slice header indices: %d and %d", index, headerIndex)
	}

	objectBefore := runtime.TypeAllocTotal(index)
	sliceBefore := runtime.TypeAllocSliceTotal(index)
	headerBefore := runtime.TypeAllocTotal(headerIndex)
	headerBackingBefore := runtime.TypeAllocSliceTotal(headerIndex)

	typeAllocChanSink = new([]elem)
	if got := runtime.TypeAllocTotal(headerIndex) - headerBefore; got != 1 {
		t.Errorf("slice header: got %d allocations, want 1", got)
	}
	typeAllocChanSink = new(elem)
	typeAllocChanSink = make([]elem, 1)
	typeAllocChanSink = make([]elem, 0)
	typeAllocChanSink = []elem{{}}
	typeAllocChanSink = typeAllocSliceLiteral(elem{})
	typeAllocChanSink = reflect.MakeSlice(reflect.TypeFor[[]elem](), 1, 1).Interface()

	if got := runtime.TypeAllocTotal(index) - objectBefore; got != 1 {
		t.Errorf("element objects: got %d allocations, want 1", got)
	}
	if got := runtime.TypeAllocSliceTotal(index) - sliceBefore; got != 4 {
		t.Errorf("slice backing: got %d allocations, want 4", got)
	}
	if got := runtime.TypeAllocSliceTotal(headerIndex) - headerBackingBefore; got != 0 {
		t.Errorf("slice header backing: got %d allocations, want 0", got)
	}
}

func TestTypeAllocSlotBytes(t *testing.T) {
	type tiny byte
	type noscan [33]byte
	type scan struct {
		p *int
		b byte
	}
	type header [128]*int

	for _, test := range []struct {
		typ reflect.Type
		run func() unsafe.Pointer
	}{
		{reflect.TypeFor[tiny](), func() unsafe.Pointer {
			p := new(tiny)
			typeAllocChanSink = p
			return unsafe.Pointer(p)
		}},
		{reflect.TypeFor[noscan](), func() unsafe.Pointer {
			p := new(noscan)
			typeAllocChanSink = p
			return unsafe.Pointer(p)
		}},
		{reflect.TypeFor[scan](), func() unsafe.Pointer {
			p := new(scan)
			typeAllocChanSink = p
			return unsafe.Pointer(p)
		}},
		{reflect.TypeFor[header](), func() unsafe.Pointer {
			p := new(header)
			typeAllocChanSink = p
			return unsafe.Pointer(p)
		}},
	} {
		index := runtime.TypeAllocIndex((*abi.Type)(reflect.ValueOf(test.typ).UnsafePointer()))
		before := runtime.TypeAllocObjectBytes(index)
		first, second := test.run(), test.run()
		firstSlot, secondSlot := runtime.TypeAllocSlotSize(first), runtime.TypeAllocSlotSize(second)
		want := firstSlot + secondSlot
		// If sanitizer overhead sends tiny past the tiny allocator,
		// it is accounted for using the actual span slot.
		if test.typ == reflect.TypeFor[tiny]() && firstSlot == 16 && secondSlot == 16 {
			want = 2 * uint64(test.typ.Size())
		}
		if got := runtime.TypeAllocObjectBytes(index) - before; got != want {
			t.Errorf("%v object bytes: got %d, want %d", test.typ, got, want)
		}
	}

	index := runtime.TypeAllocIndex(abi.TypeFor[header]())
	before := runtime.TypeAllocSliceBytes(index)
	small := make([]header, 1, 2)
	large := make([]header, 1, 129)
	typeAllocChanSink = small
	typeAllocChanSink = large
	want := runtime.TypeAllocSlotSize(unsafe.Pointer(&small[0])) + runtime.TypeAllocSlotSize(unsafe.Pointer(&large[0]))
	if got := runtime.TypeAllocSliceBytes(index) - before; got != want {
		t.Errorf("slice backing bytes: got %d, want %d", got, want)
	}
}
