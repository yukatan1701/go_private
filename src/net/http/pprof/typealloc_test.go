// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.typealloc

package pprof

import (
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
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
