// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.typealloc

package pprof

import (
	"context"
	"encoding/binary"
	"fmt"
	"internal/abi"
	"internal/testenv"
	"internal/trace"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"
)

func TestTypeAlloc(t *testing.T) {
	request := func(seconds string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/debug/pprof/typealloc?seconds="+seconds, nil)
		http.DefaultServeMux.ServeHTTP(w, r)
		return w
	}
	for _, s := range []string{"-1", "0", "NaN", "xyz"} {
		if got := request(s).Code; got != http.StatusBadRequest {
			t.Errorf("seconds=%s returned %d, want 400", s, got)
		}
	}
	w := request("0.01")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("unexpected response: %d %v", w.Code, w.Header())
	}
	read := func() uint64 {
		t.Helper()
		if w.Body.Len() < 8 {
			t.Fatal("truncated dump")
		}
		return binary.LittleEndian.Uint64(w.Body.Next(8))
	}
	n := read()
	if n != uint64(runtime.GOMAXPROCS(0)) {
		t.Fatalf("unexpected P count %d", n)
	}
	var width uint64
	for i := uint64(0); i < n; i++ {
		count := read()
		if count < 2 || (i > 0 && count != width) || count > uint64(w.Body.Len()/8) {
			t.Fatalf("invalid counter count %d on P %d", count, i)
		}
		width = count
		w.Body.Next(int(count) * 8)
	}
	if w.Body.Len() != 0 {
		t.Fatalf("%d trailing bytes", w.Body.Len())
	}
}

type typeAllocTraceResponse struct {
	*httptest.ResponseRecorder
	onWrite func()
}

func (w *typeAllocTraceResponse) Write(p []byte) (int, error) {
	if w.onWrite != nil {
		w.onWrite()
		w.onWrite = nil
	}
	return w.ResponseRecorder.Write(p)
}

type traceSelectedObject [31]byte
type traceOtherObject [33]byte

var (
	traceSelectedSink *traceSelectedObject
	traceOtherSink    *traceOtherObject
	traceSliceSink    []traceSelectedObject
	traceUnknownSinks [2]reflect.Value
)

//go:noinline
func allocateTraceUnknown(object, slice reflect.Type) {
	traceSelectedSink = new(traceSelectedObject)
	traceUnknownSinks[0] = reflect.New(object)
	traceUnknownSinks[1] = reflect.MakeSlice(slice, 1, 3)
}

func TestTypeAllocTrace(t *testing.T) {
	if os.Getenv("GO_PPROF_TYPEALLOC_TRACE_CHILD") == "" {
		cmd := testenv.Command(t, testenv.Executable(t), "-test.run=^TestTypeAllocTrace$")
		cmd.Dir = t.TempDir()
		cmd.Env = append(os.Environ(), "GO_PPROF_TYPEALLOC_TRACE_CHILD=1", "GODEBUG=tracetypealloc=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if _, err := os.Stat(filepath.Join(cmd.Dir, "typealloc.bin")); !os.IsNotExist(err) {
			t.Fatalf("expected no automatic typealloc dump, stat returned %v", err)
		}
		return
	}

	hash := abi.TypeFor[traceSelectedObject]().Hash
	dynamic := reflect.StructOf([]reflect.StructField{
		{Name: "TypeAllocTraceDynamicField", Type: reflect.TypeFor[[31]byte]()},
	})
	dynamicSlice := reflect.SliceOf(dynamic)
	for _, test := range []struct {
		query   string
		unknown bool
		want    [2]int // object and slice backing event counts
	}{
		{fmt.Sprintf("&typehash=0x%08x", hash), false, [2]int{1, 1}},
		{"&typehash=unknown", true, [2]int{1, 1}},
		{"", false, [2]int{}},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		w := &typeAllocTraceResponse{ResponseRecorder: httptest.NewRecorder(), onWrite: func() {
			if test.unknown {
				allocateTraceUnknown(dynamic, dynamicSlice)
				// Force runfinq to grow its untyped call frame during the trace.
				done := make(chan struct{})
				runtime.SetFinalizer(new([128]byte), func(*[128]byte) [4096]byte {
					close(done)
					return [4096]byte{}
				})
				runtime.GC()
				select {
				case <-done:
				case <-time.After(4 * time.Second):
					t.Error("finalizer did not run during the trace")
				}
			} else {
				traceSelectedSink = new(traceSelectedObject)
				traceOtherSink = new(traceOtherObject)
				traceSliceSink = make([]traceSelectedObject, 1, 3)
			}
			cancel()
		}}
		r := httptest.NewRequest("GET", "/debug/pprof/trace?seconds=5"+test.query, nil).WithContext(ctx)
		http.DefaultServeMux.ServeHTTP(w, r)
		cancel()
		if w.Code != http.StatusOK {
			t.Fatalf("trace%s returned %d: %s", test.query, w.Code, w.Body)
		}

		reader, err := trace.NewReader(w.Body)
		if err != nil {
			t.Fatal(err)
		}
		var got [2]int
		var typeID uint64
		var sizes, userSizes [2]uint64
		sawUntyped := false
		for {
			event, err := reader.ReadEvent()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if event.Kind() == trace.EventExperimental && event.Experimental().Name == "TypeAllocObject" {
				exp := event.Experimental()
				if len(exp.Args) != 5 || exp.ArgNames[1] != "isslice" || exp.ArgNames[2] != "size" || exp.ArgNames[3] != "usersize" || exp.Args[1] > 1 {
					t.Fatalf("invalid allocation event arguments: %v", exp)
				}
				if test.unknown {
					if exp.Args[0] == 0 && exp.Args[1] == 0 && exp.Args[2] >= 4096 {
						sawUntyped = true
					}
					// Other runtime activity can also allocate in bucket zero.
					found := false
					for frame := range event.Stack().Frames() {
						if frame.Func == "net/http/pprof.allocateTraceUnknown" {
							found = true
							break
						}
					}
					if !found {
						continue
					}
				}
				got[exp.Args[1]]++
				sizes[exp.Args[1]] = exp.Args[2]
				userSizes[exp.Args[1]] = exp.Args[3]
				if exp.Args[0] == 0 || event.Stack() == trace.NoStack {
					t.Errorf("missing type or stack ID in %v", event)
				}
				if typeID == 0 {
					typeID = exp.Args[0]
				} else if exp.Args[0] != typeID {
					t.Errorf("got allocation type ID %d, want %d", exp.Args[0], typeID)
				}
			}
		}
		if test.unknown && !sawUntyped {
			t.Error("trace is missing the untyped finalizer frame allocation")
		}
		if got != test.want {
			t.Errorf("trace%s recorded %v object and slice backing events, want %v", test.query, got, test.want)
		}
		if test.query != "" {
			payload := uint64(abi.TypeFor[traceSelectedObject]().Size_)
			if want := [2]uint64{payload, 3 * payload}; userSizes != want {
				t.Errorf("user sizes for object and slice backing: got %v, want %v", userSizes, want)
			}
			if sizes[0] <= payload || sizes[1] <= 3*payload || sizes[0] >= sizes[1] {
				t.Errorf("unexpected rounded sizes for object and slice backing: %v", sizes)
			}
		}
	}
}

func TestTypeAllocTraceInvalidHash(t *testing.T) {
	for _, query := range []string{"typehash=", "typehash=-1", "typehash=0x100000000", "typehash=1&typehash=2"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/debug/pprof/trace?"+query, nil)
		Trace(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s returned %d, want 400", query, w.Code)
		}
	}
}
