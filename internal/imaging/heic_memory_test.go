//go:build wasm2go

package imaging

import (
	"reflect"
	"testing"
)

func TestTheHEICDecoderStillHasTheFieldsItsMemoryCapIsSetThrough(t *testing.T) {
	t.Parallel()
	if newHEICModule == nil {
		t.Fatal("the decoder library has no pool of instances under the name used here")
	}
	module := reflect.TypeOf(newHEICModule()).Elem()
	for name, want := range map[string]reflect.Type{"maxMem": reflect.TypeFor[int64](), "memory": reflect.TypeFor[[]byte]()} {
		if f, ok := module.FieldByName(name); !ok || f.Type != want {
			t.Errorf("the decoder's instance has no field %s of type %s", name, want)
		}
	}
}
