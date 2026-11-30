package service

import (
	"context"
	stderrors "errors"
	"testing"

	"github.com/frankbardon/pulse/errors"
)

// requirePathDetail asserts err is SERVICE_RESOURCE with details.path
// equal to want (the path the message names).
func requirePathDetail(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	var ce *errors.CodedError
	if !stderrors.As(err, &ce) {
		t.Fatalf("error %v is not a *CodedError", err)
	}
	if ce.Code != errors.SERVICE_RESOURCE {
		t.Fatalf("code = %s, want SERVICE_RESOURCE (%v)", ce.Code, err)
	}
	if got, _ := ce.Details["path"].(string); got != want {
		t.Fatalf("details.path = %q, want %q (details %v, message %q)", got, want, ce.Details, ce.Message)
	}
	if ce.Cause == nil {
		t.Error("the filesystem error was dropped as the Cause")
	}
}

// TestPathResource_MissingCohortAndShard: every open of a missing
// cohort, shard archive or shard source is SERVICE_RESOURCE carrying
// details.path — the path its message names.
func TestPathResource_MissingCohortAndShard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	schema, shards, _ := canonicalThreeShards()
	svc, _ := setupShardArchive(t, "arch.pulse", schema, shards, [][]uint64{})

	cases := []struct {
		name string
		run  func() error
		path string
	}{
		{"open cohort", func() error { _, err := svc.Open(ctx, "missing.pulse"); return err }, "missing.pulse"},
		{"open exact", func() error { _, err := svc.OpenExact(ctx, "missing.pulse"); return err }, "missing.pulse"},
		{"open anchor archive", func() error { _, err := svc.Open(ctx, "gone.pulse#s1.pulse"); return err }, "gone.pulse"},
		{"count records", func() error { _, err := svc.CountRecords(ctx, "missing.pulse"); return err }, "missing.pulse"},
		{"add shard source", func() error { _, err := svc.AddShard(ctx, "arch.pulse", "gone_shard.pulse"); return err }, "gone_shard.pulse"},
		{"create archive source", func() error {
			_, err := svc.CreateShardArchive(ctx, "new.pulse", []string{"gone_shard.pulse"})
			return err
		}, "gone_shard.pulse"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			requirePathDetail(t, c.run(), c.path)
		})
	}
}
