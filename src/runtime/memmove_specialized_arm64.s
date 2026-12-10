// Copyright 2014 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

#include "textflag.h"

// Each entry point uses the memmove ABI: R0 = to, R1 = from, R2 = n.
// The caller must ensure n is in the range indicated by the name.
// As in memmove, all source bytes are loaded before the first store.

TEXT runtime·memmove_0<ABIInternal>(SB), NOSPLIT|NOFRAME, $0-24
	RET

TEXT runtime·memmove_1<ABIInternal>(SB), NOSPLIT|NOFRAME, $0-24
	MOVBU	(R1), R6
	MOVB	R6, (R0)
	RET

TEXT runtime·memmove_2_3<ABIInternal>(SB), NOSPLIT|NOFRAME, $0-24
	ADD	R1, R2, R4 // R4 points just past the last source byte
	ADD	R0, R2, R5 // R5 points just past the last destination byte
	MOVHU	(R1), R6
	MOVHU	-2(R4), R7
	MOVH	R6, (R0)
	MOVH	R7, -2(R5)
	RET

TEXT runtime·memmove_4_7<ABIInternal>(SB), NOSPLIT|NOFRAME, $0-24
	ADD	R1, R2, R4 // R4 points just past the last source byte
	ADD	R0, R2, R5 // R5 points just past the last destination byte
	MOVWU	(R1), R6
	MOVWU	-4(R4), R7
	MOVW	R6, (R0)
	MOVW	R7, -4(R5)
	RET

TEXT runtime·memmove_8_16<ABIInternal>(SB), NOSPLIT|NOFRAME, $0-24
	ADD	R1, R2, R4 // R4 points just past the last source byte
	ADD	R0, R2, R5 // R5 points just past the last destination byte
	MOVD	(R1), R6
	MOVD	-8(R4), R7
	MOVD	R6, (R0)
	MOVD	R7, -8(R5)
	RET

TEXT runtime·memmove_17_32<ABIInternal>(SB), NOSPLIT|NOFRAME, $0-24
	LDP	(R1), (R6, R7)
	ADD	R1, R2, R4          // R4 points just past the last source byte
	LDP	-16(R4), (R12, R13)
	STP	(R6, R7), (R0)
	ADD	R0, R2, R5          // R5 points just past the last destination byte
	STP	(R12, R13), -16(R5)
	RET

TEXT runtime·memmove_33_64<ABIInternal>(SB), NOSPLIT|NOFRAME, $0-24
	ADD	R1, R2, R4          // R4 points just past the last source byte
	ADD	R0, R2, R5          // R5 points just past the last destination byte
	LDP	(R1), (R6, R7)
	LDP	16(R1), (R8, R9)
	LDP	-32(R4), (R10, R11)
	LDP	-16(R4), (R12, R13)
	STP	(R6, R7), (R0)
	STP	(R8, R9), 16(R0)
	STP	(R10, R11), -32(R5)
	STP	(R12, R13), -16(R5)
	RET

TEXT runtime·memmove_65_96<ABIInternal>(SB), NOSPLIT|NOFRAME, $0-24
	ADD	R1, R2, R4          // R4 points just past the last source byte
	ADD	R0, R2, R5          // R5 points just past the last destination byte
	LDP	(R1), (R6, R7)
	LDP	16(R1), (R8, R9)
	LDP	-32(R4), (R10, R11)
	LDP	-16(R4), (R12, R13)
	LDP	32(R1), (R14, R15)
	LDP	48(R1), (R16, R17)
	STP	(R6, R7), (R0)
	STP	(R8, R9), 16(R0)
	STP	(R14, R15), 32(R0)
	STP	(R16, R17), 48(R0)
	STP	(R10, R11), -32(R5)
	STP	(R12, R13), -16(R5)
	RET

TEXT runtime·memmove_97_128<ABIInternal>(SB), NOSPLIT|NOFRAME, $0-24
	ADD	R1, R2, R4          // R4 points just past the last source byte
	ADD	R0, R2, R5          // R5 points just past the last destination byte
	LDP	(R1), (R6, R7)
	LDP	16(R1), (R8, R9)
	LDP	-32(R4), (R10, R11)
	LDP	-16(R4), (R12, R13)
	LDP	32(R1), (R14, R15)
	LDP	48(R1), (R16, R17)
	LDP	-64(R4), (R2, R3)
	LDP	-48(R4), (R1, R4)
	STP	(R2, R3), -64(R5)
	STP	(R1, R4), -48(R5)
	STP	(R6, R7), (R0)
	STP	(R8, R9), 16(R0)
	STP	(R14, R15), 32(R0)
	STP	(R16, R17), 48(R0)
	STP	(R10, R11), -32(R5)
	STP	(R12, R13), -16(R5)
	RET
