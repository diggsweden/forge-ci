// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func TestGate(t *testing.T) {
	pid, err := strconv.Atoi(os.Getenv("RECIPE_PID"))
	if err != nil || pid <= 1 {
		t.Fatal("missing recipe pid")
	}
	sig := syscall.SIGTERM
	if os.Getenv("SIGNAL_TARGET") == "group" {
		pid, sig = -pid, syscall.SIGINT
	}
	t.Attr("live-case", "gitlab")
	t.Run("gitlab", func(t *testing.T) {
		guard := os.Getenv("FORGE_CI_E2E_LANE_GUARD")
		if _, err := os.Stat(guard); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Kill(pid, sig); err != nil {
			t.Fatal(err)
		}
		// If the signal is lost the leaf passes, which the parent rejects.
		for range 100 {
			if _, err := os.Stat(guard); os.IsNotExist(err) {
				t.Cleanup(func() { t.Error("interrupted") })

				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
}
