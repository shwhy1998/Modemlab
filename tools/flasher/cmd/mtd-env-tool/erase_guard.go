package main

import (
	"fmt"
	"modemlab/tools/flasher/internal/ubootenv"
)

func eraseWithValidatedWriteSize(size uint32, erase func() error) (int, error) {
	if size == 0 || uint64(size) > uint64(ubootenv.EnvSize) {
		return 0, fmt.Errorf("unexpected mtd1 writesize: %d", size)

	}
	step := int(size)
	if ubootenv.EnvSize%step != 0 || ubootenv.EnvOffset%step != 0 {
		return 0, fmt.Errorf("unexpected mtd1 writesize: %d", size)

	}
	if err := erase(); err != nil {
		return 0, fmt.Errorf("MEMERASE 0x%x+0x%x failed: %w", ubootenv.EnvOffset, ubootenv.EnvSize, err)

	}
	return step, nil
}
