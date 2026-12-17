// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.typealloc

package pprof

import (
	"bytes"
	"testing"
	"time"
)

func TestTypeAllocCancel(t *testing.T) {
	done := make(chan struct{})
	close(done)
	var buf bytes.Buffer
	if err := WriteTypeAlloc(&buf, time.Hour, done); err != nil || buf.Len() != 0 {
		t.Fatalf("canceled collection wrote %d bytes, err %v", buf.Len(), err)
	}
	if err := WriteTypeAlloc(&buf, time.Millisecond, nil); err != nil || buf.Len() == 0 {
		t.Fatalf("next collection wrote %d bytes, err %v", buf.Len(), err)
	}
}
