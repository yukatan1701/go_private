// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.typealloc && unix

package runtime_test

import (
	"encoding/binary"
	"internal/abi"
	"internal/testenv"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

type typeAllocObject [32]byte

var (
	typeAllocSink          *typeAllocObject
	typeAllocSliceDumpSink []typeAllocObject
)

func TestTypeAllocDump(t *testing.T) {
	if mode := os.Getenv("GO_TYPEALLOC_CHILD"); mode != "" {
		typeAllocSink = new(typeAllocObject)
		typeAllocSliceDumpSink = make([]typeAllocObject, 1, 3)
		if mode == "timed" {
			// Wait for the delayed reset to discard the first allocation.
			index := abi.TypeFor[typeAllocObject]().Index[0]
			deadline := time.Now().Add(10 * time.Second)
			for runtime.TypeAllocTotal(index) != 0 || runtime.TypeAllocSliceTotal(index) != 0 {
				if time.Now().After(deadline) {
					t.Fatal("timed out waiting for the counter reset")
				}
				time.Sleep(20 * time.Millisecond)
			}
			for range 7 {
				typeAllocSink = new(typeAllocObject)
				typeAllocSliceDumpSink = make([]typeAllocObject, 1, 3)
			}
			for {
				if _, err := os.Stat("typealloc.bin"); err == nil {
					break
				} else if !os.IsNotExist(err) || time.Now().After(deadline) {
					t.Fatal(err)
				}
				time.Sleep(20 * time.Millisecond)
			}
			typeAllocSink = new(typeAllocObject)
			typeAllocSliceDumpSink = make([]typeAllocObject, 1, 3)
		}
		return
	}

	exe := testenv.Executable(t)
	for _, tc := range []struct {
		mode    string
		options string
		want    uint64
	}{
		{"exit", "", 1},
		{"early", ",typeallocduration=60", 1},
		{"timed", ",typeallocdelay=1,typeallocduration=1", 7},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			cmd := testenv.Command(t, exe, "-test.run=^TestTypeAllocDump$")
			cmd.Dir = t.TempDir()
			cmd.Env = append(os.Environ(), "GO_TYPEALLOC_CHILD="+tc.mode, "GODEBUG=typealloc=1"+tc.options)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			data, err := os.ReadFile(filepath.Join(cmd.Dir, "typealloc.bin"))
			if err != nil {
				t.Fatal(err)
			}
			index := uint64(abi.TypeFor[typeAllocObject]().Index[0])
			if len(data) < 16 || index == 0 {
				t.Fatal("missing snapshot header or type index")
			}
			ps := binary.LittleEndian.Uint64(data)
			data = data[8:]
			var objects, sliceBacking, objectBytes, sliceBytes uint64
			for range ps {
				if len(data) < 8 {
					t.Fatal("missing row")
				}
				n := binary.LittleEndian.Uint64(data)
				data = data[8:]
				if n%4 != 0 || index >= n/4 || n > uint64(len(data)/8) {
					t.Fatal("invalid counter row")
				}
				objects += binary.LittleEndian.Uint64(data[index*8:])
				sliceBacking += binary.LittleEndian.Uint64(data[(n/4+index)*8:])
				objectBytes += binary.LittleEndian.Uint64(data[(n/2+index)*8:])
				sliceBytes += binary.LittleEndian.Uint64(data[(3*(n/4)+index)*8:])
				data = data[n*8:]
			}
			if objectBytes != tc.want*32 || sliceBytes != tc.want*3*32 {
				t.Fatalf("got %d object bytes and %d slice backing bytes, want %d and %d", objectBytes, sliceBytes, tc.want*32, tc.want*3*32)
			}
			if len(data) != 0 || objects != tc.want || sliceBacking != tc.want {
				t.Fatalf("got %d object allocations, %d slice backing allocations, and %d trailing bytes, want %d of each allocation kind", objects, sliceBacking, len(data), tc.want)
			}
		})
	}
}
