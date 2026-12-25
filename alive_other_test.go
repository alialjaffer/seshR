//go:build !darwin

package main

import (
	"testing"
	"time"
)

func TestAliveRejectsNonPositivePID(t *testing.T) {
	for _, pid := range []int{0, -1} {
		if alive(pid, time.Now()) {
			t.Errorf("alive(%d) = true, want false", pid)
		}
	}
}
