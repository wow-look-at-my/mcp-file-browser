#include "textflag.h"

// void streamCallback(stream, info, count, paths, flags, ids)
//
// An FSEventStreamCallback on a libdispatch thread, with a C stack and no g. It
// keeps the callee-saved registers of the C ABI. Each event goes to info->fd as
// the id, the flags, the length of the path, and the path.
TEXT ·streamCallback(SB),NOSPLIT|NOFRAME,$0
	SUB	$96, RSP
	MOVD	R19, 24(RSP)
	MOVD	R20, 32(RSP)
	MOVD	R21, 40(RSP)
	MOVD	R22, 48(RSP)
	MOVD	R23, 56(RSP)
	MOVD	R24, 64(RSP)
	MOVD	R27, 72(RSP)
	MOVD	R30, 80(RSP)
	MOVD	R1, R19
	MOVD	R2, R20
	MOVD	R3, R21
	MOVD	R4, R22
	MOVD	R5, R23
next:
	CBZ	R20, done
	MOVD	(R21), R0
	MOVD	8(R19), R12
	BL	(R12)
	MOVD	R0, R24
	MOVD	(R23), R1
	MOVD	R1, 0(RSP)
	MOVWU	(R22), R1
	MOVW	R1, 8(RSP)
	MOVW	R24, 12(RSP)
	MOVD	0(R19), R0
	MOVD	RSP, R1
	MOVD	$16, R2
	MOVD	16(R19), R12
	BL	(R12)
	MOVD	0(R19), R0
	MOVD	(R21), R1
	MOVD	R24, R2
	MOVD	16(R19), R12
	BL	(R12)
	ADD	$8, R21
	ADD	$4, R22
	ADD	$8, R23
	SUB	$1, R20
	B	next
done:
	MOVD	24(RSP), R19
	MOVD	32(RSP), R20
	MOVD	40(RSP), R21
	MOVD	48(RSP), R22
	MOVD	56(RSP), R23
	MOVD	64(RSP), R24
	MOVD	72(RSP), R27
	MOVD	80(RSP), R30
	ADD	$96, RSP
	RET

// createStream(call *createCall) calls call.fn with the arguments in call.
TEXT ·createStream(SB),NOSPLIT|NOFRAME,$0
	MOVD	R0, R9
	MOVD	0(R9), R0
	MOVD	8(R9), R1
	MOVD	16(R9), R2
	MOVD	24(R9), R3
	MOVD	32(R9), R4
	MOVD	40(R9), R5
	MOVD	48(R9), R12
	FMOVD	56(R9), F0
	B	(R12)

TEXT ·doNothing(SB),NOSPLIT|NOFRAME,$0
	RET

TEXT ·streamCallbackPC(SB),NOSPLIT,$0-8
	MOVD	$·streamCallback(SB), R0
	MOVD	R0, ret+0(FP)
	RET

TEXT ·createStreamPC(SB),NOSPLIT,$0-8
	MOVD	$·createStream(SB), R0
	MOVD	R0, ret+0(FP)
	RET

TEXT ·doNothingPC(SB),NOSPLIT,$0-8
	MOVD	$·doNothing(SB), R0
	MOVD	R0, ret+0(FP)
	RET
