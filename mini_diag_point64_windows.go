//go:build windows && (amd64 || arm64)

package main

// mdPointArgs passes a POINT by value: on 64-bit Windows it is one
// argument, x in the low half and y in the high half.
func mdPointArgs(x, y int32) []uintptr {
	return []uintptr{uintptr(uint32(x)) | uintptr(uint32(y))<<32}
}
