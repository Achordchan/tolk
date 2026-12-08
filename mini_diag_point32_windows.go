//go:build windows && (386 || arm)

package main

// mdPointArgs passes a POINT by value: on 32-bit Windows it is two
// arguments, x then y.
func mdPointArgs(x, y int32) []uintptr {
	return []uintptr{uintptr(uint32(x)), uintptr(uint32(y))}
}
