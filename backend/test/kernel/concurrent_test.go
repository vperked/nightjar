package kernel_test

import (
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"nightjar/internal/kernel"
)

func TestChecksMayOverlap(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	m := kernel.New(filepath.Join(t.TempDir(), "k.json"), nil)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 3 {
				m.CheckStability()
				m.CheckReboot()
			}
		})
	}
	wg.Go(func() { m.CheckCrashes(1) })
	wg.Wait()
}
