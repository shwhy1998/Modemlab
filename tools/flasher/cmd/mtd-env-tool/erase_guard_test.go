package main

import (
	"errors"
	"testing"
)

func TestEraseWriteSizeGuard(t *testing.T) {
	for _, size := range []uint32{0, 3, ^uint32(0)} {
		called := false
		step, err := eraseWithValidatedWriteSize(size, func() error { called = true; return nil })
		if err == nil || called || step != 0 {
			t.Fatalf("invalid size %d: step=%d err=%v called=%v", size, step, err, called)
		}
	}
	called := 0
	step, err := eraseWithValidatedWriteSize(2048, func() error { called++; return nil })
	if err != nil || step != 2048 || called != 1 {
		t.Fatalf("valid: step=%d err=%v called=%d", step, err, called)
	}
	want := errors.New("erase failed")
	called = 0
	step, err = eraseWithValidatedWriteSize(2048, func() error { called++; return want })
	if step != 0 || !errors.Is(err, want) || called != 1 {
		t.Fatalf("erase error: step=%d err=%v called=%d", step, err, called)
	}
}
