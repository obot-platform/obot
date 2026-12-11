package client

import (
	"context"

	"gorm.io/gorm"
)

// The IDs of the locks taken with withAdvisoryLock. They must not change, so replicas running different versions
// during an upgrade take the same lock.
const (
	claudeProvisionAdvisoryLockID  int64 = 672046923
	computeAdvisoryLockID          int64 = 0x6f626f744d435043 // "obotMCPC"
	tunnelPolicyAdvisoryLockID     int64 = 0x6f626f7454554e4c // "obotTUNL"
	tunnelAssignmentAdvisoryLockID int64 = 0x6f626f7454554e41 // "obotTUNA"
)

// withAdvisoryLock runs fn while holding the Postgres advisory lock id, which is held across Obot replicas.
//
// A transaction of its own holds the lock until fn returns. That transaction holds a database connection while it
// waits, and fn's queries use others. Waiting at the gate first keeps a replica's waiters from filling the pool and
// stalling the holder: only one caller per replica holds or waits for the lock.
func (c *Client) withAdvisoryLock(ctx context.Context, id int64, fn func() error) error {
	return c.withGate(ctx, id, func() error {
		return c.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", id).Error; err != nil {
				return err
			}
			return fn()
		})
	})
}

// withGate runs fn once this process's other callers for the lock id are done, or returns when ctx ends first.
func (c *Client) withGate(ctx context.Context, id int64, fn func() error) error {
	gate, ok := c.lockGates.Load(id)
	if !ok {
		gate, _ = c.lockGates.LoadOrStore(id, make(chan struct{}, 1))
	}
	select {
	case gate.(chan struct{}) <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-gate.(chan struct{}) }()
	return fn()
}

// WithComputeLock runs fn while holding the lock that serializes the writes that change compute, so compute can be
// counted and a write made without another replica's change landing in between. Those writes are made by storage on its
// own connections, not in a gateway transaction, so the lock is held around fn.
//
// SQLite runs a single replica on a single connection, which fn needs, so there the gate is the whole lock.
func (c *Client) WithComputeLock(ctx context.Context, fn func() error) error {
	if c.db.WithContext(ctx).Name() != "postgres" {
		return c.withGate(ctx, computeAdvisoryLockID, fn)
	}
	return c.withAdvisoryLock(ctx, computeAdvisoryLockID, fn)
}

// WithTunnelPolicyLock runs fn while holding the lock that serializes the writes that change what a tunnel allows, or
// that depend on it, so that the check each of them makes sees the others' writes, including those made by another
// replica. Those writes are made by storage on its own connections, not in a gateway transaction, so the lock is held
// around fn.
//
// SQLite runs a single replica on a single connection, which fn needs, so there the gate is the whole lock.
func (c *Client) WithTunnelPolicyLock(ctx context.Context, fn func() error) error {
	if c.db.WithContext(ctx).Name() != "postgres" {
		return c.withGate(ctx, tunnelPolicyAdvisoryLockID, fn)
	}
	return c.withAdvisoryLock(ctx, tunnelPolicyAdvisoryLockID, fn)
}

// WithTunnelAssignmentLock runs fn while holding the lock that serializes clearing a catalog entry's tunnel assignment
// with catalog sync moving one to a renamed entry. Each spans two objects, so without the lock a clear could miss a copy
// the move is about to make.
//
// It is separate from the tunnel policy lock because storage admission takes that lock for the move's write. Nothing
// takes this lock while holding the tunnel policy lock, so the two cannot deadlock.
func (c *Client) WithTunnelAssignmentLock(ctx context.Context, fn func() error) error {
	if c.db.WithContext(ctx).Name() != "postgres" {
		return c.withGate(ctx, tunnelAssignmentAdvisoryLockID, fn)
	}
	return c.withAdvisoryLock(ctx, tunnelAssignmentAdvisoryLockID, fn)
}
