package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// parseSize parses "25M", "2G", "1.5GB", "1024" (bytes) into bytes. Units are 1024-based.
func parseSize(s string) (uint64, error) {
	t := strings.ToUpper(strings.TrimSpace(s))
	t = strings.TrimSuffix(t, "B")
	mult := uint64(1)
	if t != "" {
		switch t[len(t)-1] {
		case 'K':
			mult = 1 << 10
		case 'M':
			mult = 1 << 20
		case 'G':
			mult = 1 << 30
		case 'T':
			mult = 1 << 40
		}
		if mult != 1 {
			t = t[:len(t)-1]
		}
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
	if err != nil || v <= 0 || math.IsInf(v, 0) || math.IsNaN(v) {
		return 0, fmt.Errorf("invalid size %q (expected e.g. 25M, 2G)", s)
	}
	return uint64(math.Ceil(v * float64(mult))), nil
}

// requestDiskMB returns size plus a 25% margin, in whole MB (rounded up).
func requestDiskMB(size uint64) uint64 {
	const mb = 1 << 20
	withMargin := size + (size+3)/4
	return (withMargin + mb - 1) / mb
}
