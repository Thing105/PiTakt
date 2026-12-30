package main

import (
	"encoding/binary"
	"os"
)

func auxClockTicks() float64 {
	raw, _ := os.ReadFile("/proc/self/auxv")
	for len(raw) >= 16 {
		key := binary.NativeEndian.Uint64(raw[:8])
		value := binary.NativeEndian.Uint64(raw[8:16])
		if key == 17 && value > 0 {
			return float64(value)
		}
		raw = raw[16:]
	}
	return 100
}
