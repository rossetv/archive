//go:build !wasm2go

package imaging

func withinMemory(decode func() error) error { return decode() }
