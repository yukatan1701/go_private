// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.typealloc

package pprof

import (
	"net/http"
	"runtime/pprof"
	"strconv"
	"time"
)

func init() {
	http.HandleFunc(handlerPrefix()+"/debug/pprof/typealloc", TypeAlloc)
	extraProfiles = append(extraProfiles, "typealloc")
	profileDescriptions["typealloc"] = "Allocation counts by P and type index. Set seconds to specify the collection interval."
}

// TypeAlloc serves a binary type allocation profile for the duration given
// by the seconds query parameter (default 1). See [pprof.WriteTypeAlloc].
func TypeAlloc(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	d := time.Second
	if s := r.FormValue("seconds"); s != "" {
		sec, err := strconv.ParseFloat(s, 64)
		d = time.Duration(sec * float64(time.Second))
		if err != nil || !(sec > 0 && sec < 1<<63/float64(time.Second)) || d <= 0 {
			serveError(w, http.StatusBadRequest, "seconds must be a positive duration")
			return
		}
	}
	configureWriteDeadline(w, r, d.Seconds())
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="typealloc.bin"`)
	if err := pprof.WriteTypeAlloc(w, d, r.Context().Done()); err == pprof.ErrTypeAllocBusy {
		serveError(w, http.StatusConflict, err.Error())
	}
}
