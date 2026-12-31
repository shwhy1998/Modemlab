package main

import "crypto/sha256"

// restoreBinding is a process-local correlation, not hardware authentication.
type restoreBinding struct {
	bootID    string
	stockHash [32]byte
}

func newRestoreBinding(bootID string, stock []byte) *restoreBinding {
	return &restoreBinding{bootID: bootID, stockHash: sha256.Sum256(stock)}
}

func (b *restoreBinding) matches(bootID string, stock []byte) bool {
	return b != nil && b.bootID != "" && b.bootID == bootID && b.stockHash == sha256.Sum256(stock)
}
