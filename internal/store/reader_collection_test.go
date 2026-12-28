package store

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestAReaderNotGivenACollectionReadsAnotherCollection(t *testing.T) {
	s := newStore(t)
	reader := sam
	reader.Collections = nil
	d, err := s.Get(context.Background(), reader, 6)
	if err != nil || d.Collection != (api.Ref{Name: otherCollection}) {
		t.Errorf("%v %+v", err, d.Collection)
	}
}
