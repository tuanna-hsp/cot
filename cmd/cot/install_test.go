package main

import (
	"strings"
	"testing"
)

func TestRunnerInstallPinsReleases(t *testing.T) {
	for v, want := range map[string]bool{"v0.3.1": true, "dev": false, "v0.3.1-4-gabc123": false, "18ea936-dirty": false} {
		got := strings.Contains(runnerInstall(v, "https://cot.example", "tok"), "--version "+v)
		if got != want {
			t.Errorf("version %q pinned: %v, want %v", v, got, want)
		}
	}
}
