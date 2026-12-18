//go:build integration

package integration

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thunter/snowstate/pkg/snowstate/ids"
	"github.com/thunter/snowstate/pkg/snowstate/sfconn"
	"github.com/thunter/snowstate/pkg/snowstate/store/snowflake"
)

// readerViews are every view a reader is granted: the Inventory, graph and
// Explorer views, each also combined in CONTROL under schema_per_project.
var readerViews = []string{"STATE_RESOURCES", "VERSION_PROVENANCE", "CURRENT_INSTANCES", "CURRENT_OUTPUTS", "GRAPH_STATES",
	"CURRENT_STATE_LINKS", "GRAPH_NODES_HISTORY", "GRAPH_EDGES_HISTORY", "GRAPH_NODES", "GRAPH_EDGES",
	"STATE_SUMMARY", "LOCK_SUMMARY", "AUDIT_EVENTS"}

// projectStore makes a schema_per_project Install with two projects, removed
// after the test.
func projectStore(t *testing.T) (st *snowflake.Store, control, projA, projB string) {
	t.Helper()
	ctx := context.Background()
	db, err := sfconn.Open(ctx, connConfig(""))
	require.NoError(t, err)
	suffix := strings.ToUpper(ids.V4()[:8])
	control = "BACKEND_IT_CTL_" + suffix
	st = snowflake.New(snowflake.Options{
		DB: db, Database: os.Getenv("SNOWSTATE_IT_DATABASE"), Schema: "UNUSED", ControlSchema: control,
		Tenancy: snowflake.TenancySchemaPerProject, QueryTag: "snowstate_it",
	})
	t.Cleanup(func() { _ = st.Close() })
	projA, projB = "it"+suffix+"a", "it"+suffix+"b"
	t.Cleanup(func() {
		for _, schema := range []string{control, snowflake.ProjectSchema(projA), snowflake.ProjectSchema(projB)} {
			_, err := admin.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+os.Getenv("SNOWSTATE_IT_DATABASE")+"."+schema)
			assert.NoError(t, err)
		}
	})
	_, err = st.Migrate(ctx, false)
	require.NoError(t, err)
	for _, name := range []string{projA, projB} {
		_, err := st.CreateProject(ctx, snowflake.ProjectRequest{Name: name})
		require.NoError(t, err)
	}
	return st, control, projA, projB
}

func linkingState(target, missing string) []byte {
	link := func(name, key string) string {
		return fmt.Sprintf(`{"mode":"data","type":"terraform_remote_state","name":%q,"provider":"p","instances":[{"attributes":{
			"backend":"http","config":{"value":{"address":"https://snowstate.example/v1/states/%s"},"type":["object",{"address":"string"}]}}}]}`, name, key)
	}
	return []byte(`{"version":4,"serial":1,"lineage":"l","resources":[` + link("net", target) + `,` + link("gone", missing) + `]}`)
}

// TestInventoryViewsAreCombinedAcrossProjects checks every Inventory and
// graph view in the control schema spans projects, and that a link to a
// state in another project resolves there though it can't in its own schema.
func TestInventoryViewsAreCombinedAcrossProjects(t *testing.T) {
	ctx := context.Background()
	st, control, projA, projB := projectStore(t)
	dbName := os.Getenv("SNOWSTATE_IT_DATABASE")
	in := func(schema, view string) string { return dbName + "." + schema + "." + view }
	s := newService(t, st)
	keyA, keyB, missing := projA+"/app/prod", projB+"/net/prod", projB+"/nothing/here"
	_, err := s.Put(ctx, alice, keyB, "", []byte(`{"version":4,"serial":1,"lineage":"l","resources":[
		{"module":"module.m","mode":"managed","type":"t","name":"a","provider":"p","instances":[{"dependencies":["module.m.t.b"]}]},
		{"module":"module.m","mode":"managed","type":"t","name":"b","provider":"p","instances":[{}]}],
		"outputs":{"o":{"value":"v","type":"string"}}}`), nil)
	require.NoError(t, err)
	_, err = s.Put(ctx, alice, keyA, "", linkingState(keyB, missing), nil)
	require.NoError(t, err)
	for _, k := range []string{keyA, keyB} { // so the lock and audit views have a row in each project
		_, err = s.Lock(ctx, alice, httpLock(k, "lock-"+k))
		require.NoError(t, err)
	}
	s.FlushAudit()

	for _, view := range readerViews {
		var keys int
		require.NoError(t, admin.QueryRowContext(ctx, "SELECT COUNT(DISTINCT STATE_KEY) FROM "+in(control, view)+
			" WHERE STATE_KEY IN (?, ?)", keyA, keyB).Scan(&keys), view)
		want := 2
		if view == "CURRENT_OUTPUTS" || view == "CURRENT_STATE_LINKS" {
			want = 1 // only the target has an output, and only the reader has links
		}
		assert.Equal(t, want, keys, "%s spans both projects", view)
	}

	inGraph := func(schema, target string) bool {
		var b bool
		require.NoError(t, admin.QueryRowContext(ctx, "SELECT TARGET_IN_GRAPH FROM "+in(schema, "CURRENT_STATE_LINKS")+
			" WHERE STATE_KEY = ? AND TARGET_KEY = ?", keyA, target).Scan(&b))
		return b
	}
	assert.False(t, inGraph(snowflake.ProjectSchema(projA), keyB), "the project's own schema can't see the target")
	assert.True(t, inGraph(control, keyB), "the combined view can")
	assert.False(t, inGraph(control, missing))

	for _, level := range []string{"resource", "instance"} {
		for _, view := range [][2]string{{"GRAPH_NODES", "GRAPH_EDGES"}, {"GRAPH_NODES_HISTORY", "GRAPH_EDGES_HISTORY"}} {
			where := " WHERE STATE_KEY IN (?, ?) AND LEVEL = ?"
			nodes := readNodes(t, "", "SELECT ID, LABEL, KIND, COALESCE(PARENT_ID, '') FROM "+in(control, view[0])+where, []any{keyA, keyB, level})
			edges := readEdges(t, "", "SELECT SOURCE_ID, TARGET_ID, KIND, DANGLING FROM "+in(control, view[1])+where, []any{keyA, keyB, level})
			from := keyA + "#data.terraform_remote_state.net"
			gone := keyA + "#data.terraform_remote_state.gone"
			if level == "instance" {
				from, gone = from+"#instance", gone+"#instance"
			}
			assert.Contains(t, edges, edge{Source: from, Target: keyB, Kind: "reads state"}, "%s %s", view[1], level)
			assert.Contains(t, edges, edge{Source: gone, Target: keyA + "#state:" + missing, Kind: "reads state", Dangling: true})
			assert.NotContains(t, nodes, node{ID: keyA + "#state:" + keyB, Label: keyB, Kind: "missing"}, "no placeholder for a target that exists")
			assert.Contains(t, nodes, node{ID: keyA + "#state:" + missing, Label: missing, Kind: "missing"})
			assertEveryEdgeHasBothEnds(t, nodes, edges)
		}
	}

	// A reader granted only the control schema's views reads both projects
	// through them, and no table in any schema.
	conn := readerRole(t, control)
	assertReaderSeesOnlyViews(t, conn, control)
	var keys int
	require.NoError(t, conn.QueryRowContext(ctx, "SELECT COUNT(DISTINCT STATE_KEY) FROM "+in(control, "GRAPH_NODES")+
		" WHERE STATE_KEY IN (?, ?)", keyA, keyB).Scan(&keys))
	assert.Equal(t, 2, keys)
	for _, project := range []string{projA, projB} {
		_, tables := objects(t, snowflake.ProjectSchema(project))
		for _, table := range tables {
			var n int
			err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+in(snowflake.ProjectSchema(project), table)).Scan(&n)
			assert.Error(t, err, "the reader must not read table %s", table)
		}
	}
}

// TestMigrateRebuildsTheCombinedViews covers an Install upgraded to
// Inventory: its projects exist already, so no project create rebuilds them.
func TestMigrateRebuildsTheCombinedViews(t *testing.T) {
	ctx := context.Background()
	st, control, _, _ := projectStore(t)
	dbName := os.Getenv("SNOWSTATE_IT_DATABASE")
	_, err := admin.ExecContext(ctx, "DROP VIEW "+dbName+"."+control+".GRAPH_EDGES")
	require.NoError(t, err)

	_, err = st.Migrate(ctx, false)
	require.NoError(t, err)
	var n int
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+dbName+"."+control+".GRAPH_EDGES").Scan(&n))
}
