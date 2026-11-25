// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package extra

import (
	"bytes"
	"testing"
)

// TestEmitProfileEmpty checks that a profile without any depths is emitted as
// the compact func_number == -1 form.
func TestEmitProfileEmpty(t *testing.T) {
	for _, stats := range [][]depthStat{
		nil,
		{},
	} {
		gs := &globalStat{depthStats: stats}
		var buf bytes.Buffer
		if err := gs.emitProfile(&buf, profileSlice); err != nil {
			t.Fatalf("emitProfile() error: %v", err)
		}
		const want = "EXTRA SLICE PROFILE V1\n-1\n"
		if got := buf.String(); got != want {
			t.Errorf("emitProfile(%v) = %q, want %q", stats, got, want)
		}
	}
}

// TestEmitProfileNonEmptyDepths checks that a contiguous prefix of non-empty
// depths is emitted, so the number of depth sections matches the max_depth
// header.
func TestEmitProfileNonEmptyDepths(t *testing.T) {
	gs := &globalStat{
		hashToString: map[stringHash]string{0: "pkg.doAppend", 1: "pkg.caller"},
		depthStats: []depthStat{
			{
				stacks: []profileStack{{
					frames:       []profileFrame{{funchash: funcHash(0), line: "10"}},
					startCap:     0,
					predictedCap: 4,
				}},
			},
			{
				stacks: []profileStack{{
					frames: []profileFrame{
						{funchash: funcHash(0), line: "10"},
						{funchash: funcHash(1), line: "20"},
					},
					startCap:     0,
					predictedCap: 64,
				}},
			},
		},
	}
	var buf bytes.Buffer
	if err := gs.emitProfile(&buf, profileSlice); err != nil {
		t.Fatalf("emitProfile() error: %v", err)
	}
	const want = "EXTRA SLICE PROFILE V1\n2\n0 pkg.doAppend\n1 pkg.caller\n1\n1\n1 0 10 0 4\n1\n2 0 10 1 20 0 64\n"
	if got := buf.String(); got != want {
		t.Errorf("emitProfile() = %q, want %q", got, want)
	}
}
