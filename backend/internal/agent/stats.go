package agent

import (
	"context"
	"fmt"
	"os/exec"

	"github.com/vpn-project/backend/internal/xray"
)

// QueryStats collects and resets XRay counters through its loopback API.
func QueryStats(ctx context.Context, binary string) ([]xray.TrafficStat, error) {
	if binary == "" {
		binary = defaultXRayBinary
	}
	cmd := exec.CommandContext(ctx, binary, "api", "statsquery", "--server=127.0.0.1:10085", "-reset", "true")
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("query xray stats: %w", err)
	}
	return xray.ParseStatsResponse(string(output))
}
