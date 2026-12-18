//go:build integration

package integration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thunter/snowstate/pkg/snowstate/service"
	"github.com/thunter/snowstate/pkg/snowstate/store"
)

// columns lists a view's columns in order.
func columns(t *testing.T, view string) []string {
	t.Helper()
	rows, err := admin.QueryContext(context.Background(), "SELECT * FROM "+inSchema(view)+" LIMIT 0")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	require.NoError(t, err)
	require.NoError(t, rows.Err())
	return cols
}

func lockRef(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])
}

// The views Explorer reads in place of STATES, LOCKS and AUDIT_LOG show what
// a timeline needs and leave out lock IDs, free text and addresses (SPEC §14.4).
func TestExplorerViewsShowNoLockIDsFreeTextOrAddresses(t *testing.T) {
	ctx := store.WithRequestMeta(context.Background(), store.RequestMeta{RequestID: "req-x", RemoteAddr: "203.0.113.9"})
	s := newService(t, newStore(t), func(o *service.Options) {
		o.AuditDetail = map[string]any{
			"run_url": "https://github.com/o/r/actions/runs/7", "repository": "o/r", "actor": "someone", "sha": "abc",
		}
	})
	k := key(t)
	const secret = "free text that must not reach a reader"
	lock := httpLock(k, "lock-id-explorer")
	lock.Info, lock.Path = secret, secret
	lock.RawJSON = []byte(`{"ID":"lock-id-explorer","Info":"` + secret + `"}`)
	_, err := s.Lock(ctx, alice, lock)
	require.NoError(t, err)
	_, err = s.Put(ctx, alice, k, "lock-id-explorer", body(1), nil)
	require.NoError(t, err)
	s.FlushAudit()

	assert.Equal(t, []string{"STATE_KEY", "PROJECT", "CURRENT_VERSION_ID", "SERIAL", "LINEAGE", "TF_VERSION", "STATE_MD5",
		"SIZE_BYTES", "CREATED_AT", "UPDATED_AT", "UPDATED_BY", "DELETED_AT"}, columns(t, "STATE_SUMMARY"))
	assert.Equal(t, []string{"STATE_KEY", "LOCK_REF", "SOURCE", "OPERATION", "WHO", "TF_VERSION", "LOCK_CREATED",
		"ACQUIRED_AT", "ACQUIRED_BY"}, columns(t, "LOCK_SUMMARY"))
	assert.Equal(t, []string{"EVENT_ID", "EVENT_TIME", "PRINCIPAL", "ACTION", "STATE_KEY", "VERSION_ID", "LOCK_REF",
		"RESULT", "HTTP_STATUS", "RUN_URL", "REPOSITORY"}, columns(t, "AUDIT_EVENTS"))

	var ref, op string
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT LOCK_REF, OPERATION FROM "+inSchema("LOCK_SUMMARY")+
		" WHERE STATE_KEY = ?", k).Scan(&ref, &op))
	assert.Equal(t, lockRef("lock-id-explorer"), ref, "a lock is named by a hash of its ID")
	assert.Equal(t, "OperationTypeApply", op)

	rows, err := admin.QueryContext(ctx, "SELECT ACTION, LOCK_REF, RUN_URL, REPOSITORY FROM "+inSchema("AUDIT_EVENTS")+
		" WHERE STATE_KEY = ? ORDER BY EVENT_TIME", k)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	actions := map[string]bool{}
	for rows.Next() {
		var action, ref, runURL, repo string
		require.NoError(t, rows.Scan(&action, &ref, &runURL, &repo))
		actions[action] = true
		assert.Equal(t, lockRef("lock-id-explorer"), ref, action)
		assert.Equal(t, "https://github.com/o/r/actions/runs/7", runURL)
		assert.Equal(t, "o/r", repo)
	}
	require.NoError(t, rows.Err())
	assert.True(t, actions["LOCK"] && actions["PUT"], "lock and write events: %v", actions)

	// No value anywhere in the three views holds the lock ID, the free text or
	// the address.
	for _, view := range []string{"STATE_SUMMARY", "LOCK_SUMMARY", "AUDIT_EVENTS"} {
		var all string
		require.NoError(t, admin.QueryRowContext(ctx, "SELECT COALESCE(LISTAGG(TO_JSON(OBJECT_CONSTRUCT_KEEP_NULL(*)), ' '), '') FROM "+
			inSchema(view)+" WHERE STATE_KEY = ?", k).Scan(&all))
		require.NotEmpty(t, all, view)
		for _, needle := range []string{"lock-id-explorer", secret, "203.0.113.9", "someone"} {
			assert.False(t, strings.Contains(all, needle), "%s shows %q", view, needle)
		}
	}
}
