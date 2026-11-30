package agent

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestQueryStatsUsesLoopbackXRayCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper is a POSIX shell script")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "xray")
	argsPath := filepath.Join(dir, "args")
	script := `#!/bin/sh
printf '%s\n' "$@" > "` + argsPath + `"
printf '%s' '{"stat":[{"name":"user>>>client-1@traffic->uplink","value":12},{"name":"user>>>client-1@traffic->downlink","value":34}]}'
`
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	stats, err := QueryStats(context.Background(), binary)
	if err != nil {
		t.Fatalf("QueryStats() error = %v", err)
	}
	if len(stats) != 1 || stats[0].UUID != "client-1" || stats[0].Uplink != 12 || stats[0].Downlink != 34 {
		t.Fatalf("stats = %#v", stats)
	}
	argsData, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Fields(string(argsData))
	want := []string{"api", "statsquery", "--server=127.0.0.1:10085", "-reset", "true"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %#v, want %#v", args, want)
	}
}
