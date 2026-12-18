//go:build integration

package integration

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thunter/snowstate/pkg/snowstate/ids"
)

// readerRole makes a role holding what the Foundation gives <DB>_READER, USAGE
// and SELECT on views, in each schema, and returns a connection using only
// that role. SNOWSTATE_IT_ROLE must be able to create roles; the test skips
// when it can't.
func readerRole(t *testing.T, schemas ...string) *sql.Conn {
	t.Helper()
	ctx := context.Background()
	dbName := os.Getenv("SNOWSTATE_IT_DATABASE")
	role := "SNOWSTATE_IT_READER_" + strings.ToUpper(strings.ReplaceAll(ids.V4(), "-", "")[:8])
	if _, err := admin.ExecContext(ctx, "CREATE ROLE "+role); err != nil {
		t.Skipf("SNOWSTATE_IT_ROLE can't create a reader role: %v", err)
	}
	t.Cleanup(func() {
		_, err := admin.ExecContext(ctx, "DROP ROLE IF EXISTS "+role)
		assert.NoError(t, err)
	})
	stmts := []string{
		"GRANT ROLE " + role + " TO USER " + os.Getenv("SNOWSTATE_IT_USER"),
		"GRANT USAGE ON DATABASE " + dbName + " TO ROLE " + role,
		"GRANT USAGE ON WAREHOUSE " + os.Getenv("SNOWSTATE_IT_WAREHOUSE") + " TO ROLE " + role,
	}
	for _, schema := range schemas {
		stmts = append(stmts, "GRANT USAGE ON SCHEMA "+dbName+"."+schema+" TO ROLE "+role,
			"GRANT SELECT ON ALL VIEWS IN SCHEMA "+dbName+"."+schema+" TO ROLE "+role)
	}
	for _, stmt := range stmts {
		_, err := admin.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	conn, err := admin.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() {
		// Discard the session rather than return it to the pool, so no later
		// test runs as the reader.
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
	})
	for _, stmt := range []string{"USE ROLE " + role, "USE SECONDARY ROLES NONE"} {
		_, err := conn.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	return conn
}

// objects lists a schema's views and tables, as the admin sees them.
func objects(t *testing.T, schema string) (views, tables []string) {
	t.Helper()
	rows, err := admin.QueryContext(context.Background(), "SELECT TABLE_NAME, TABLE_TYPE FROM "+os.Getenv("SNOWSTATE_IT_DATABASE")+
		".INFORMATION_SCHEMA.TABLES WHERE TABLE_SCHEMA = ? ORDER BY 1", schema)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var name, typ string
		require.NoError(t, rows.Scan(&name, &typ))
		if typ == "VIEW" {
			views = append(views, name)
		} else {
			tables = append(tables, name)
		}
	}
	require.NoError(t, rows.Err())
	return views, tables
}

// assertReaderSeesOnlyViews checks the reader can query every view in the
// schemas and no table or stage.
func assertReaderSeesOnlyViews(t *testing.T, conn *sql.Conn, schemas ...string) {
	t.Helper()
	ctx := context.Background()
	dbName := os.Getenv("SNOWSTATE_IT_DATABASE")
	for _, schema := range schemas {
		views, tables := objects(t, schema)
		require.NotEmpty(t, views)
		require.NotEmpty(t, tables)
		for _, v := range views {
			var n int
			assert.NoError(t, conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+dbName+"."+schema+"."+v).Scan(&n), "the reader reads %s.%s", schema, v)
		}
		for _, table := range tables {
			var n int
			err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+dbName+"."+schema+"."+table).Scan(&n)
			assert.Error(t, err, "the reader must not read table %s.%s", schema, table)
		}
		if _, err := conn.ExecContext(ctx, "LIST @"+dbName+"."+schema+".STATE_BLOBS"); err == nil {
			t.Errorf("the reader must not list the stage in %s", schema)
		}
	}
}

// TestTheReaderRoleSeesViewsAndNoTables writes a state with Inventory and
// checks a role with the reader's grants reads every view and no table.
func TestTheReaderRoleSeesViewsAndNoTables(t *testing.T) {
	ctx := context.Background()
	s := newService(t, newStore(t))
	k := key(t)
	_, err := s.Put(ctx, alice, k, "", []byte(`{"version":4,"serial":1,"lineage":"l","resources":[
		{"mode":"managed","type":"t","name":"a","provider":"p","instances":[{"attributes":{"name":"n"}}]}]}`), nil)
	require.NoError(t, err)

	conn := readerRole(t, schema)
	views, _ := objects(t, schema)
	for _, want := range inventoryViews {
		assert.Contains(t, views, want)
	}
	assertReaderSeesOnlyViews(t, conn, schema)

	var n int
	require.NoError(t, conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+inSchema("CURRENT_INSTANCES")+" WHERE STATE_KEY = ?", k).Scan(&n))
	assert.Equal(t, 1, n, "the reader sees the Inventory itself, not only empty views")
}
