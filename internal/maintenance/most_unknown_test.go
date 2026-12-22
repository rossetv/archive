package maintenance

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTheCleanUpTakesNothingWhenItWouldTakeMostFiles(t *testing.T) {
	old := noon.Add(-48 * time.Hour)

	t.Run("an empty database beside a household's files", func(t *testing.T) {
		e := newEnv(t)
		a, _ := putOld(t, e, "one", old)
		b, _ := putOld(t, e, "two", old)
		res, err := e.RunOnce(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !exists(a) || !exists(b) {
			t.Error("files were moved away")
		}
		if res.OK {
			t.Error("the run does not say anything is wrong")
		}
	})

	t.Run("files already set aside", func(t *testing.T) {
		e := newEnv(t)
		var aside []string
		for _, name := range []string{"ab/" + sha('a'), "ab/" + sha('b')} {
			p := filepath.Join(e.dir, "orphans", filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			long := noon.Add(-OrphanRetention - time.Hour)
			if err := os.Chtimes(p, long, long); err != nil {
				t.Fatal(err)
			}
			aside = append(aside, p)
		}
		if _, err := e.RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		for _, p := range aside {
			if !exists(p) {
				t.Error("a set-aside file was deleted")
			}
		}
	})
}
