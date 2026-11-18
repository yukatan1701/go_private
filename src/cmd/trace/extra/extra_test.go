// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package extra

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"

	"internal/trace/raw"
	"internal/trace/tracev2"
	"internal/trace/version"
)

const emptyProfile = "EXTRA SLICE PROFILE V1\n-1\n"

type synthTrace struct {
	t   *testing.T
	buf bytes.Buffer
	w   *raw.Writer
	v   version.Version
}

func newSynthTrace(t *testing.T) *synthTrace {
	t.Helper()
	s := &synthTrace{t: t, v: version.Go126}
	w, err := raw.NewWriter(&s.buf, s.v)
	if err != nil {
		t.Fatal(err)
	}
	s.w = w
	return s
}

func (s *synthTrace) event(ev tracev2.EventType, args []uint64, data []byte) {
	s.t.Helper()
	if err := s.w.WriteEvent(raw.Event{Version: s.v, Ev: ev, Args: args, Data: data}); err != nil {
		s.t.Fatal(err)
	}
}

func (s *synthTrace) growslice(stack, oldPtr, newPtr uint64, oldCap, newCap int) {
	s.event(tracev2.EvGrowslice, []uint64{1, oldPtr, newPtr, uint64(oldCap), uint64(newCap), stack}, nil)
}

func (s *synthTrace) stack(id, funcID, fileID, line uint64) {
	s.event(tracev2.EvStack, []uint64{id, 1, 0, funcID, fileID, line}, nil)
}

func (s *synthTrace) str(id uint64, name string) {
	s.event(tracev2.EvString, []uint64{id}, []byte(name))
}

// chains emits enough profitable chains (0 -> 4 -> 64) on stack 1 to pass the
// filtering thresholds.
func (s *synthTrace) chains() {
	s.chainsN(120)
}

// chainsN emits n profitable chains (0 -> 4 -> 64) on stack 1.
func (s *synthTrace) chainsN(n int) {
	for i := 0; i < n; i++ {
		p1 := uint64(0x2000 * (i + 1))
		p2 := 0x200000 + p1
		s.growslice(1, 0, p1, 0, 4)
		s.growslice(1, p1, p2, 4, 64)
	}
}

func (s *synthTrace) tables(withStrings bool) {
	s.stack(1, 1, 3, 12)
	if withStrings {
		s.str(1, "pkg.doAppend")
		s.str(3, "pkg.go")
	}
}

func (s *synthTrace) bytes() []byte {
	return s.buf.Bytes()
}

// runExtraTrace runs ProcessExtraTrace and captures its stdout and stderr,
// which the function writes directly to the process streams.
func runExtraTrace(t *testing.T, data []byte) (stdout, stderr string, err error) {
	t.Helper()
	oldStdout, oldStderr := os.Stdout, os.Stderr
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = outW, errW
	defer func() {
		os.Stdout, os.Stderr = oldStdout, oldStderr
		outR.Close()
		errR.Close()
	}()

	runErr := ProcessExtraTrace(bytes.NewReader(data), "")
	outW.Close()
	errW.Close()
	out, err := io.ReadAll(outR)
	if err != nil {
		t.Fatal(err)
	}
	errOut, err := io.ReadAll(errR)
	if err != nil {
		t.Fatal(err)
	}
	return string(out), string(errOut), runErr
}

// TestProcessExtraTraceEmptyProfile checks that an empty profile is explained
// on stderr instead of being emitted silently.
func TestProcessExtraTraceEmptyProfile(t *testing.T) {
	tests := []struct {
		name       string
		build      func(*synthTrace)
		wantStderr string
	}{
		{
			name: "no growslice events",
			build: func(s *synthTrace) {
				s.event(tracev2.EvEndOfGeneration, nil, nil)
			},
			wantStderr: "no growslice events found; re-run with GODEBUG=tracegrowslice=1",
		},
		{
			name: "growslice events without stacks",
			build: func(s *synthTrace) {
				s.growslice(1, 0, 0x1000, 0, 4)
				s.event(tracev2.EvEndOfGeneration, nil, nil)
			},
			wantStderr: "no stacks with frames and strings",
		},
		{
			name: "too little data",
			build: func(s *synthTrace) {
				s.growslice(1, 0, 0x1000, 0, 4)
				s.tables(true)
				s.event(tracev2.EvEndOfGeneration, nil, nil)
			},
			wantStderr: "not enough data to compute a profile",
		},
		{
			name: "no profitable stacks",
			// 90 chains pass filterStacks (180 growslice events in total) but
			// stay below the 100-chain threshold of a trimmed stack, so every
			// stack is dropped after filtering.
			build: func(s *synthTrace) {
				s.chainsN(90)
				s.tables(true)
				s.event(tracev2.EvEndOfGeneration, nil, nil)
			},
			wantStderr: "no stack had enough chains or a profitable prediction",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSynthTrace(t)
			tt.build(s)
			out, stderr, err := runExtraTrace(t, s.bytes())
			if err != nil {
				t.Fatalf("ProcessExtraTrace() error: %v", err)
			}
			if out != emptyProfile {
				t.Errorf("stdout = %q, want %q", out, emptyProfile)
			}
			if !strings.Contains(stderr, tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, tt.wantStderr)
			}
		})
	}
}

// TestProcessExtraTraceTruncated checks that a trace cut before the final
// EvEndOfGeneration still contributes its data when the stack and string
// tables were written completely.
func TestProcessExtraTraceTruncated(t *testing.T) {
	// A partial growslice event: a continuation byte (0x80) followed by EOF.
	partialEvent := []byte{byte(tracev2.EvGrowslice), 0x01, 0x80}

	tests := []struct {
		name      string
		build     func(*synthTrace) []byte
		wantEmpty bool
	}{
		{
			name: "ends exactly on an event boundary",
			build: func(s *synthTrace) []byte {
				s.chains()
				s.tables(true)
				return s.bytes()
			},
		},
		{
			name: "cut in the middle of an event",
			build: func(s *synthTrace) []byte {
				s.chains()
				s.tables(true)
				return append(s.bytes(), partialEvent...)
			},
		},
		{
			name: "cut before the string table",
			build: func(s *synthTrace) []byte {
				s.chains()
				s.tables(false)
				return s.bytes()
			},
			wantEmpty: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSynthTrace(t)
			data := tt.build(s)
			out, stderr, err := runExtraTrace(t, data)
			if err != nil {
				t.Fatalf("ProcessExtraTrace() error: %v", err)
			}
			if tt.wantEmpty {
				if out != emptyProfile {
					t.Errorf("stdout = %q, want %q", out, emptyProfile)
				}
				if !strings.Contains(stderr, "no stacks with frames and strings") {
					t.Errorf("stderr = %q, want it to mention incomplete stacks", stderr)
				}
				return
			}
			if out == emptyProfile {
				t.Fatalf("stdout = empty profile, want data from the partial generation")
			}
			if stderr != "" {
				t.Errorf("stderr = %q, want no warning", stderr)
			}
			if !strings.Contains(out, "0 pkg.doAppend") {
				t.Errorf("stdout does not contain the profiled function:\n%s", out)
			}
		})
	}
}

// TestProcessExtraTraceMissingStrings checks that a generation terminated by
// EvEndOfGeneration is rejected if it references strings that were never
// written.
func TestProcessExtraTraceMissingStrings(t *testing.T) {
	s := newSynthTrace(t)
	s.chains()
	s.tables(false)
	s.event(tracev2.EvEndOfGeneration, nil, nil)

	_, _, err := runExtraTrace(t, s.bytes())
	if err == nil {
		t.Fatal("ProcessExtraTrace() = nil error, want missing string error")
	}
	if !strings.Contains(err.Error(), "missing function string") {
		t.Errorf("ProcessExtraTrace() error = %q, want it to mention a missing function string", err)
	}
}
