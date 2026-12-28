//go:build wasm2go

package imaging

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"syscall"
	"unsafe"

	"github.com/rossetv/archive/internal/limits"
)

// The HEIC decoder's instances. It has no setting for the memory they may use.
//
//go:linkname heicModules github.com/gen2brain/heic.modPool
var heicModules sync.Pool

var (
	newHEICModule = heicModules.New
	heicMu        sync.Mutex // held while heicModules is changed
)

// withinMemory runs decode with a decoder that is refused more memory than
// limits.HEICMemory. All of it is mapped at the start: only what is used takes
// room, it is never copied to grow, and it is given back at once.
func withinMemory(decode func() error) (err error) {
	heicMu.Lock()
	defer heicMu.Unlock()
	var mapped [][]byte
	heicModules = sync.Pool{New: func() any {
		m := newHEICModule()
		mem, err := syscall.Mmap(-1, 0, limits.HEICMemory, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
		if err != nil {
			panic(err)
		}
		mapped = append(mapped, mem)
		v := reflect.ValueOf(m).Elem()
		pages := (*int64)(unsafe.Pointer(v.FieldByName("maxMem").UnsafeAddr()))   // #nosec G103 -- the decoder's own field
		memory := (*[]byte)(unsafe.Pointer(v.FieldByName("memory").UnsafeAddr())) // #nosec G103 -- the decoder's own field
		*pages = limits.HEICMemory >> 16
		*memory = mem[:copy(mem, *memory)]
		return m
	}}
	defer func() {
		// It stops with a panic when it is refused memory it cannot do without.
		if p := recover(); p != nil {
			err = errors.New(fmt.Sprint(p))
		}
		heicModules = sync.Pool{New: newHEICModule}
		for _, mem := range mapped {
			_ = syscall.Munmap(mem)
		}
	}()
	return decode()
}
