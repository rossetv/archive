package pdf

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/sandbox"
)

func TestEveryThreadOfTheProcessHasNoNewPrivs(t *testing.T) {
	t.Parallel()
	if err := sandbox.Available(); err != nil {
		t.Skip("no sandbox here:", err)
	}
	cmd := exec.Command(os.Args[0])
	cmd.Env = []string{childEnv + "=" + New().cacheDir}
	if _, err := cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	var ready answer
	if _, err := imaging.ReadAnswer(out, &ready); err != nil || ready.err() != nil {
		t.Fatal(err, ready.err())
	}
	threads, err := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/status", cmd.Process.Pid))
	if err != nil || len(threads) == 0 {
		t.Fatalf("%d threads, %v", len(threads), err)
	}
	for _, path := range threads {
		status, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(status), "\nNoNewPrivs:\t1\n") {
			t.Errorf("%s: no NoNewPrivs: 1", path)
		}
	}
}
