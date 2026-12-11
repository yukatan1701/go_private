// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package test

import (
	"fmt"
	"internal/testenv"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPGOMemmove(t *testing.T) {
	testenv.MustHaveGoRun(t)
	switch runtime.GOARCH {
	case "amd64", "arm64", "386":
	default:
		t.Skip("test requires inline moves of 4 and 8 bytes")
	}

	dir := t.TempDir()
	const program = `package main
func move(dst, src []byte) int {
	return copy(dst, src)
}
//go:noinline
func left(buf []byte, n int) int {
	return move(buf[:n], buf[1:1+n])
}
//go:noinline
func right(buf []byte, n int) int {
	return move(buf[1:1+n], buf[:n])
}
//go:noinline
func shallow(dst, src []byte) int {
	return move(dst, src)
}
//go:noinline
func ambiguous(buf []byte, n int) int {
	return copy(buf[:n], buf[1:1+n]) + copy(buf[1:1+n], buf[:n])
}
//go:noinline
func fixed(dst, src *[8]byte) {
	copy(dst[:], src[:])
}
func main() {
	for _, n := range []int{0, 4, 6, 8, 21, 31, 97, 257} {
		var buf [300]byte
		for i := range buf { buf[i] = byte(i) }
		if left(buf[:], n) != n { panic("left length") }
		for i := 0; i < n; i++ {
			if buf[i] != byte(i+1) { panic("left overlap") }
		}
		for i := range buf { buf[i] = byte(i) }
		if right(buf[:], n) != n { panic("right length") }
		for i := 0; i < n; i++ {
			if buf[i+1] != byte(i) { panic("right overlap") }
		}
		if shallow(buf[:n], buf[1:]) != n || ambiguous(buf[:], n) != 2*n {
			panic("copy length")
		}
		var dst, src [8]byte
		src[7] = 1
		fixed(&dst, &src)
		if dst != src { panic("fixed copy") }
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(program), 0666); err != nil {
		t.Fatal(err)
	}

	// The first field of each size pair is deliberately unrelated to the
	// predicted byte length. The two inlined contexts override the shallow
	// prediction, which still applies in shallow.
	const profile = `EXTRA MEMMOVE PROFILE V1
5
0 main.move
1 main.left
2 main.right
3 main.ambiguous
4 main.fixed
1
3
1 0 3 999 4
1 3 19 999 8
1 4 23 999 8
2
2 0 3 1 7 999 %d
2 0 3 2 11 999 4
`
	rangedLength, rangedCall := 257, ""
	switch {
	case runtime.GOARCH == "amd64" && runtime.GOOS != "plan9":
		rangedLength, rangedCall = 21, "call runtime.memmove_17_32"
	case runtime.GOARCH == "arm64":
		rangedLength, rangedCall = 97, "call runtime.memmove_97_128"
	}
	for _, prediction := range []struct {
		length int
		action string
	}{
		{8, "inline move"},
		{6, "inline move"},
		{0, "zero-length bypass"},
		{rangedLength, rangedCall},
		{257, ""},
	} {
		// Keep the build command identical to test that changing the profile
		// contents invalidates the package's cached compilation.
		if err := os.WriteFile(filepath.Join(dir, "memmove.prof"), fmt.Appendf(nil, profile, prediction.length), 0666); err != nil {
			t.Fatal(err)
		}
		exe := filepath.Join(dir, "test.exe")
		cmd := testenv.CleanCmdEnv(testenv.Command(t, testenv.GoToolPath(t), "build",
			"-gcflags=-memmoveprofile=memmove.prof -d=pgomemmovedebug=1,ssa/check/on", "-o", exe, "main.go"))
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("build failed: %v\n%s", err, out)
		}
		left := fmt.Sprintf("specialized memmove for length %d bytes in main.left (profile depth 1): %s", prediction.length, prediction.action)
		if prediction.action == "" {
			left = fmt.Sprintf("skipping memmove specialization for length %d bytes in main.left (profile depth 1)", prediction.length)
		}
		for _, want := range []string{
			left,
			"specialized memmove for length 4 bytes in main.right (profile depth 1)",
			"specialized memmove for length 4 bytes in main.shallow (profile depth 0)",
		} {
			if !strings.Contains(string(out), want) {
				t.Errorf("missing %q in compiler output:\n%s", want, out)
			}
		}
		if strings.Contains(string(out), "bytes in main.ambiguous") || strings.Contains(string(out), "bytes in main.fixed") {
			t.Errorf("unexpected specialization in compiler output:\n%s", out)
		}
		if out, err := testenv.Command(t, exe).CombinedOutput(); err != nil {
			t.Fatalf("program failed: %v\n%s", err, out)
		}
	}
}
