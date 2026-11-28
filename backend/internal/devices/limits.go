package devices

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Hard limits for the MVP.
const (
	MaxDevicesPerNode = 100
	MaxUsersPerNode   = 50
	MaxDevicesPerUser = 2
)

// ErrLimitExceeded is returned when a device limit would be exceeded.
var ErrLimitExceeded = errors.New("device limit exceeded")

// Queryer is implemented by both a connection pool and a transaction.
type Queryer interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// CheckLimits verifies device limits using the repository's connection pool.
func (r *Repository) CheckLimits(ctx context.Context, userID string, nodeID *string) error {
	return CheckLimits(ctx, r.pool, userID, nodeID)
}

// CheckLimits verifies device limits through the supplied pool or transaction.
func CheckLimits(ctx context.Context, db Queryer, userID string, nodeID *string) error {
	// Global per-user limit.
	var userDevices int64
	err := db.QueryRow(ctx,
		"SELECT COUNT(*) FROM devices WHERE user_id = $1 AND revoked_at IS NULL", userID,
	).Scan(&userDevices)
	if err != nil {
		return err
	}
	if userDevices >= MaxDevicesPerUser {
		return fmt.Errorf("%w: user already has %d active device(s), max %d", ErrLimitExceeded, userDevices, MaxDevicesPerUser)
	}

	if nodeID == nil || *nodeID == "" {
		return nil
	}

	// Per-node device limit.
	var nodeDevices int64
	err = db.QueryRow(ctx,
		"SELECT COUNT(*) FROM devices WHERE node_id = $1 AND revoked_at IS NULL", *nodeID,
	).Scan(&nodeDevices)
	if err != nil {
		return err
	}
	if nodeDevices >= MaxDevicesPerNode {
		return fmt.Errorf("%w: node already has %d active device(s), max %d", ErrLimitExceeded, nodeDevices, MaxDevicesPerNode)
	}

	// Per-node distinct user limit. Existing user devices on this node do not count again.
	var alreadyOnNode bool
	err = db.QueryRow(ctx,
		"SELECT EXISTS(SELECT 1 FROM devices WHERE user_id = $1 AND node_id = $2 AND revoked_at IS NULL)",
		userID, *nodeID,
	).Scan(&alreadyOnNode)
	if err != nil {
		return err
	}
	if !alreadyOnNode {
		var nodeUsers int64
		err = db.QueryRow(ctx,
			"SELECT COUNT(DISTINCT user_id) FROM devices WHERE node_id = $1 AND revoked_at IS NULL", *nodeID,
		).Scan(&nodeUsers)
		if err != nil {
			return err
		}
		if nodeUsers >= MaxUsersPerNode {
			return fmt.Errorf("%w: node already has %d user(s), max %d", ErrLimitExceeded, nodeUsers, MaxUsersPerNode)
		}
	}

	return nil
}
