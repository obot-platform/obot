package client

import (
	"context"
	"testing"
	"time"

	"github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/stretchr/testify/require"
)

// TestPostgresNewerRecoveryGrantWinsOverlappingExchanges checks that when two exchanges overlap, the newer grant's
// session wins whichever arrives first. A blocking transaction holds the session row, or an uncommitted insert of it,
// so both exchanges queue on their session write before either checks for a newer grant.
// With a row to lock, they queue in the order they arrive. Without one, PostgreSQL picks the order when the insert
// rolls back, so those cases only check the outcome.
func TestPostgresNewerRecoveryGrantWinsOverlappingExchanges(t *testing.T) {
	for _, tt := range []struct {
		name            string
		existingSession bool
		newerFirst      bool
	}{
		{
			name:            "older queues first on the session row",
			existingSession: true,
		},
		{
			name:            "newer queues first on the session row",
			existingSession: true,
			newerFirst:      true,
		},
		{
			name: "older starts first without a session row",
		},
		{
			name:       "newer starts first without a session row",
			newerFirst: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := newPostgresLifecycleTestClient(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			db := c.db.WithContext(ctx)

			issued := time.Now().Add(-time.Hour).UTC()
			grant := func(jti string, issuedAt time.Time) types.RecoveryGrant {
				return types.RecoveryGrant{
					JTI:       jti,
					Audience:  "https://obot.example.com",
					Subject:   "admin@example.com",
					Actor:     "operator@example.com",
					Reason:    "TICKET-1",
					IssuedAt:  issuedAt,
					ExpiresAt: issuedAt.Add(24 * time.Hour),
					SourceIP:  "203.0.113.7",
				}
			}
			expiresAt := time.Now().Add(time.Hour)
			if tt.existingSession {
				require.NoError(t, c.RedeemRecoveryGrant(ctx, grant("earliest", issued), "earliest-token", expiresAt))
			}

			// Hold the session row, or the slot for it, so the exchanges queue behind us.
			blocker := db.Begin()
			require.NoError(t, blocker.Error)
			defer blocker.Rollback()
			var blockerPID int64
			require.NoError(t, blocker.Raw("SELECT pg_backend_pid()").Scan(&blockerPID).Error)
			if tt.existingSession {
				require.NoError(t, blocker.Exec("SELECT id FROM recovery_sessions WHERE id = ? FOR UPDATE", recoverySessionID).Error)
			} else {
				require.NoError(t, blocker.Create(&types.RecoverySession{ID: recoverySessionID, TokenHash: "blocker", ExpiresAt: expiresAt}).Error)
			}

			// queued waits until want backends are blocked behind the blocker, directly or behind another that is.
			queued := func(want int64) {
				t.Helper()
				require.Eventually(t, func() bool {
					var count int64
					err := db.Raw(`WITH RECURSIVE queued(pid) AS (
						SELECT pid FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid))
						UNION
						SELECT a.pid FROM pg_stat_activity a JOIN queued q ON q.pid = ANY(pg_blocking_pids(a.pid))
					) SELECT count(*) FROM queued`, blockerPID).Scan(&count).Error
					return err == nil && count == want
				}, 5*time.Second, 10*time.Millisecond)
			}
			exchange := func(g types.RecoveryGrant) <-chan error {
				done := make(chan error, 1)
				go func() { done <- c.RedeemRecoveryGrant(ctx, g, g.JTI+"-token", expiresAt) }()
				return done
			}

			older, newer := grant("older", issued.Add(time.Minute)), grant("newer", issued.Add(2*time.Minute))
			first, second := older, newer
			if tt.newerFirst {
				first, second = newer, older
			}
			// Start them one at a time so they queue in this order, then let them through.
			firstDone := exchange(first)
			queued(1)
			secondDone := exchange(second)
			queued(2)
			if tt.existingSession {
				require.NoError(t, blocker.Commit().Error)
			} else {
				require.NoError(t, blocker.Rollback().Error)
			}

			// The newer grant always succeeds. The older one does only if it got through first, before the newer one
			// committed, and then the newer one replaces its session.
			errs := map[string]error{first.JTI: <-firstDone, second.JTI: <-secondDone}
			require.NoError(t, errs[newer.JTI])
			switch {
			case tt.existingSession && tt.newerFirst:
				require.ErrorIs(t, errs[older.JTI], ErrRecoveryGrantSuperseded)
			case tt.existingSession:
				require.NoError(t, errs[older.JTI])
			case errs[older.JTI] != nil:
				require.ErrorIs(t, errs[older.JTI], ErrRecoveryGrantSuperseded)
			}
			// A refused exchange changes nothing, so the older grant isn't recorded either.
			if errs[older.JTI] != nil {
				var recorded int64
				require.NoError(t, db.Model(new(types.RecoveryGrant)).Where("jti = ?", older.JTI).Count(&recorded).Error)
				require.Zero(t, recorded)
			}

			// Either way, the session is the newer grant's.
			session, err := c.GetRecoveryGrant(ctx, newer.JTI+"-token")
			require.NoError(t, err)
			require.Equal(t, newer.JTI, session.JTI)
			_, err = c.GetRecoveryGrant(ctx, older.JTI+"-token")
			require.ErrorIs(t, err, ErrRecoverySessionNotFound)
		})
	}
}
