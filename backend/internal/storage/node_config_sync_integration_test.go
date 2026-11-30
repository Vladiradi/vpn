package storage

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/vpn-project/backend/internal/nodes"
)

func TestNodeConfigSyncPostgresIntegration(t *testing.T) {
	controlDSN := migrationTestDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dsn := createMigrationTestDatabase(t, ctx, controlDSN)
	if err := MigrateUp(dsn); err != nil {
		t.Fatalf("migrate node config sync database: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect to node config sync database: %v", err)
	}
	defer pool.Close()
	repo := nodes.NewRepository(pool)
	node, _, err := repo.Create(ctx, "sync-node", "sync.example.com", "DE", nil)
	if err != nil {
		t.Fatalf("create sync node: %v", err)
	}

	hashA := strings.Repeat("a", 64)
	hashB := strings.Repeat("b", 64)
	revision, err := repo.SetDesiredConfig(ctx, node.ID, hashA)
	if err != nil || revision != 1 {
		t.Fatalf("set first desired config = revision %d, error %v", revision, err)
	}
	recorded, err := repo.RecordConfigFailure(ctx, node.ID, 1, hashA, "error-a")
	if err != nil || !recorded {
		t.Fatalf("record first failure = recorded %t, error %v", recorded, err)
	}

	revision, err = repo.SetDesiredConfig(ctx, node.ID, hashB)
	if err != nil || revision != 2 {
		t.Fatalf("set changed desired config = revision %d, error %v", revision, err)
	}
	current, err := repo.GetByID(ctx, node.ID)
	if err != nil {
		t.Fatalf("load changed desired config: %v", err)
	}
	if current.LastConfigError != nil {
		t.Fatalf("changed desired config retained old error %q", *current.LastConfigError)
	}

	recorded, err = repo.RecordConfigFailure(ctx, node.ID, 2, hashB, "error-b")
	if err != nil || !recorded {
		t.Fatalf("record second failure = recorded %t, error %v", recorded, err)
	}
	revision, err = repo.SetDesiredConfig(ctx, node.ID, hashB)
	if err != nil || revision != 2 {
		t.Fatalf("resubmit unchanged desired config = revision %d, error %v", revision, err)
	}
	current, err = repo.GetByID(ctx, node.ID)
	if err != nil {
		t.Fatalf("load unchanged desired config: %v", err)
	}
	if current.LastConfigError == nil || *current.LastConfigError != "error-b" {
		t.Fatalf("unchanged desired config cleared current error: %v", current.LastConfigError)
	}

	recorded, err = repo.RecordConfigApplied(ctx, node.ID, 2, hashB)
	if err != nil || !recorded {
		t.Fatalf("record applied config = recorded %t, error %v", recorded, err)
	}
	recorded, err = repo.RecordConfigFailure(ctx, node.ID, 2, hashB, "late failure")
	if err != nil {
		t.Fatalf("record failure after applied: %v", err)
	}
	if recorded {
		t.Fatal("failure after applied overwrote terminal success")
	}
	current, err = repo.GetByID(ctx, node.ID)
	if err != nil {
		t.Fatalf("load terminal applied config: %v", err)
	}
	if current.AppliedRevision != 2 || current.AppliedHash != hashB || current.LastConfigError != nil {
		t.Fatalf("terminal applied state changed: revision=%d hash=%q error=%v",
			current.AppliedRevision, current.AppliedHash, current.LastConfigError)
	}

	recorded, err = repo.RecordConfigFailure(ctx, node.ID, 1, hashA, "stale failure")
	if err != nil || recorded {
		t.Fatalf("stale failure = recorded %t, error %v", recorded, err)
	}
}
