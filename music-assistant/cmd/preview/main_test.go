package main

import (
	"testing"
	"time"
)

func TestPreviewDay(t *testing.T) {
	end := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC).Unix()
	original := started
	defer func() { started = original }()
	started = end - 250
	var want [2]int64
	for i := int64(0); i <= 2*cycle+1; i++ {
		if i%60 == 0 || i == 1 || i == cycle+1 {
			if got := status(end + i).Total; got != want {
				t.Fatalf("after %d seconds: got %v, want %v", i, got, want)
			}
		}
		for k, b := range traffic(end + i - started) {
			want[k] += b
		}
	}
}
