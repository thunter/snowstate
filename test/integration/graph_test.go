//go:build integration

package integration

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thunter/snowstate/pkg/snowstate/inventory"
	"github.com/thunter/snowstate/pkg/snowstate/service"
)

type node struct{ ID, Label, Kind, Parent string }

type edge struct {
	Source, Target, Kind string
	Dangling             bool
}

func graph(t *testing.T, k, level, version string) ([]node, []edge) {
	t.Helper()
	nodesView, edgesView, where, args := "GRAPH_NODES", "GRAPH_EDGES", " WHERE STATE_KEY = ? AND LEVEL = ?", []any{k, level}
	if version != "" {
		nodesView, edgesView, where, args = "GRAPH_NODES_HISTORY", "GRAPH_EDGES_HISTORY", where+" AND VERSION_ID = ?", append(args, version)
	}
	nodes := readNodes(t, k, "SELECT ID, LABEL, KIND, COALESCE(PARENT_ID, '') FROM "+inSchema(nodesView)+where, args)
	edges := readEdges(t, k, "SELECT SOURCE_ID, TARGET_ID, KIND, DANGLING FROM "+inSchema(edgesView)+where, args)
	return nodes, edges
}

// readNodes reads nodes with IDs relative to the state key, sorted by ID, and
// checks every ID is unique at the level.
func readNodes(t *testing.T, k, query string, args []any) []node {
	t.Helper()
	rows, err := admin.QueryContext(context.Background(), query, args...)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var nodes []node
	seen := map[string]bool{}
	for rows.Next() {
		var n node
		require.NoError(t, rows.Scan(&n.ID, &n.Label, &n.Kind, &n.Parent))
		require.False(t, seen[n.ID], "node IDs must be unique at a level, and %q is not", n.ID)
		seen[n.ID] = true
		n.ID, n.Parent = strings.TrimPrefix(n.ID, k), strings.TrimPrefix(n.Parent, k)
		nodes = append(nodes, n)
	}
	require.NoError(t, rows.Err())
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	return nodes
}

// readEdges reads edges with IDs relative to the state key, sorted.
func readEdges(t *testing.T, k, query string, args []any) []edge {
	t.Helper()
	rows, err := admin.QueryContext(context.Background(), query, args...)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var edges []edge
	for rows.Next() {
		var e edge
		require.NoError(t, rows.Scan(&e.Source, &e.Target, &e.Kind, &e.Dangling))
		e.Source, e.Target = strings.TrimPrefix(e.Source, k), strings.TrimPrefix(e.Target, k)
		edges = append(edges, e)
	}
	require.NoError(t, rows.Err())
	sort.Slice(edges, func(i, j int) bool {
		return edges[i].Kind+edges[i].Source+edges[i].Target < edges[j].Kind+edges[j].Source+edges[j].Target
	})
	return edges
}

func dependencies(edges []edge) []edge {
	var out []edge
	for _, e := range edges {
		if e.Kind == "dependency" {
			out = append(out, e)
		}
	}
	return out
}

// TestGraphViewsDrawTheRealState checks the graph of a state real Terraform
// wrote, at both levels, against what the stack declares.
func TestGraphViewsDrawTheRealState(t *testing.T) {
	ctx := context.Background()
	fixture, err := os.ReadFile(filepath.Join(repoRoot(t), "pkg", "snowstate", "inventory", "testdata", "terraform-state.json"))
	require.NoError(t, err)
	s := newService(t, newStore(t))
	k := key(t)
	_, err = s.Put(ctx, alice, k, "", fixture, nil)
	require.NoError(t, err)

	nodes, edges := graph(t, k, "resource", "")
	assert.Equal(t, []node{
		{ID: "", Label: k, Kind: "state"},
		{ID: "#data.terraform_remote_state.other", Label: "data.terraform_remote_state.other", Kind: "data source"},
		{ID: "#module.net", Label: "net", Kind: "module"},
		{ID: "#module.net.module.inner", Label: "inner", Kind: "module", Parent: "#module.net"},
		{ID: "#module.net.module.inner.terraform_data.route", Label: "terraform_data.route", Kind: "resource", Parent: "#module.net.module.inner"},
		{ID: "#module.net.terraform_data.subnet", Label: "terraform_data.subnet", Kind: "resource", Parent: "#module.net"},
		{ID: `#module.zone["a.b"]`, Label: `zone["a.b"]`, Kind: "module"},
		{ID: `#module.zone["a.b"].terraform_data.route`, Label: "terraform_data.route", Kind: "resource", Parent: `#module.zone["a.b"]`},
		{ID: `#module.zone["c"]`, Label: `zone["c"]`, Kind: "module"},
		{ID: `#module.zone["c"].terraform_data.route`, Label: "terraform_data.route", Kind: "resource", Parent: `#module.zone["c"]`},
		{ID: "#output.greeting", Label: "greeting", Kind: "output"},
		{ID: "#terraform_data.after_zone", Label: "terraform_data.after_zone", Kind: "resource"},
		{ID: "#terraform_data.counted", Label: "terraform_data.counted", Kind: "resource"},
		{ID: "#terraform_data.keyed", Label: "terraform_data.keyed", Kind: "resource"},
		{ID: "#terraform_data.single", Label: "terraform_data.single", Kind: "resource"},
	}, nodes)
	assert.Equal(t, []edge{
		{Source: "#module.net.terraform_data.subnet", Target: "#terraform_data.single", Kind: "dependency"},
		{Source: "#terraform_data.after_zone", Target: "#data.terraform_remote_state.other", Kind: "dependency"},
		{Source: "#terraform_data.after_zone", Target: `#module.zone["a.b"].terraform_data.route`, Kind: "dependency"},
		{Source: "#terraform_data.after_zone", Target: `#module.zone["c"].terraform_data.route`, Kind: "dependency"},
	}, dependencies(edges))
	for _, n := range nodes {
		if n.Kind != "state" {
			assert.Contains(t, edges, edge{Source: n.Parent, Target: n.ID, Kind: "contains"}, "every node hangs off its parent")
		}
	}
	assertEveryEdgeHasBothEnds(t, nodes, edges)

	nodes, edges = graph(t, k, "instance", "")
	assert.Contains(t, nodes, node{ID: "#terraform_data.counted[1]#instance", Label: "[1]", Kind: "instance", Parent: "#terraform_data.counted"})
	assert.Contains(t, nodes, node{ID: `#terraform_data.keyed["blue"]#instance`, Label: `["blue"]`, Kind: "instance", Parent: "#terraform_data.keyed"})
	assert.Contains(t, nodes, node{ID: "#terraform_data.single#instance", Label: "single", Kind: "instance", Parent: "#terraform_data.single"})
	assert.Contains(t, edges, edge{Source: "#terraform_data.counted", Target: "#terraform_data.counted[1]#instance", Kind: "contains"})
	assert.Equal(t, []edge{
		{Source: "#module.net.terraform_data.subnet#instance", Target: "#terraform_data.single#instance", Kind: "dependency"},
		{Source: "#terraform_data.after_zone#instance", Target: "#data.terraform_remote_state.other#instance", Kind: "dependency"},
		{Source: "#terraform_data.after_zone#instance", Target: `#module.zone["a.b"].terraform_data.route#instance`, Kind: "dependency"},
		{Source: "#terraform_data.after_zone#instance", Target: `#module.zone["c"].terraform_data.route#instance`, Kind: "dependency"},
	}, dependencies(edges), "both ends are Instances, with IDs of their own")
	assertEveryEdgeHasBothEnds(t, nodes, edges)
}

func TestGraphFlagsDanglingDependenciesAndKeepsHistory(t *testing.T) {
	ctx := context.Background()
	s := newService(t, newStore(t))
	k := key(t)
	first := []byte(`{"version":4,"serial":1,"lineage":"l","resources":[
		{"mode":"managed","type":"a","name":"web","provider":"p","instances":[{"index_key":0,"dependencies":["a.db"]},{"index_key":1,"dependencies":["a.db"]}]},
		{"mode":"managed","type":"a","name":"db","provider":"p","instances":[{}]}]}`)
	second := []byte(`{"version":4,"serial":2,"lineage":"l","resources":[
		{"mode":"managed","type":"a","name":"web","provider":"p","instances":[{"index_key":0,"dependencies":["a.db"]}]}]}`)
	v1, err := s.Put(ctx, alice, k, "", first, nil)
	require.NoError(t, err)
	_, err = s.Put(ctx, alice, k, "", second, nil)
	require.NoError(t, err)

	nodes, edges := graph(t, k, "resource", "")
	assert.Equal(t, []edge{{Source: "#a.web", Target: "#a.db", Kind: "dependency", Dangling: true}}, dependencies(edges))
	assert.Contains(t, nodes, node{ID: "#a.db", Label: "a.db", Kind: "missing"}, "a dangling edge still ends at a node")
	nodes, edges = graph(t, k, "instance", "")
	assert.Equal(t, []edge{{Source: "#a.web[0]#instance", Target: "#a.db", Kind: "dependency", Dangling: true}}, dependencies(edges))
	assert.Contains(t, nodes, node{ID: "#a.db", Label: "a.db", Kind: "missing"})
	assertEveryEdgeHasBothEnds(t, nodes, edges)

	_, edges = graph(t, k, "instance", v1.ID)
	assert.Equal(t, []edge{
		{Source: "#a.web[0]#instance", Target: "#a.db#instance", Kind: "dependency"},
		{Source: "#a.web[1]#instance", Target: "#a.db#instance", Kind: "dependency"},
	}, dependencies(edges), "the history view still has the first version, with nothing dangling")
}

// assertEveryEdgeHasBothEnds checks what graph libraries need: no edge points
// at a node that isn't there.
func assertEveryEdgeHasBothEnds(t *testing.T, nodes []node, edges []edge) {
	t.Helper()
	ids := map[string]bool{}
	for _, n := range nodes {
		ids[n.ID] = true
	}
	for _, e := range edges {
		assert.True(t, ids[e.Source], "edge source %q has no node", e.Source)
		assert.True(t, ids[e.Target], "edge target %q has no node", e.Target)
	}
}

// TestIdentityReachesTheViews checks identifying attributes on Instances and
// graph nodes, and that a sensitive one never does, even when allowlisted.
func TestIdentityReachesTheViews(t *testing.T) {
	ctx := context.Background()
	rules := inventory.Rules{IdentityAttributes: []string{"name", "password"}}
	s := newService(t, newStore(t), func(o *service.Options) { o.InventoryRules = &rules })
	k := key(t)
	b := []byte(`{"version":4,"serial":1,"lineage":"l","resources":[
		{"mode":"managed","type":"db","name":"main","provider":"p","instances":[
			{"attributes":{"name":"orders","password":"hunter2-SECRET"},"sensitive_attributes":[[{"type":"get_attr","value":"password"}]]}]},
		{"mode":"managed","type":"web","name":"pool","provider":"p","instances":[
			{"index_key":0,"attributes":{"name":"web-0"}},{"index_key":1,"attributes":{"name":"web-1"}}]},
		{"mode":"managed","type":"lb","name":"edge","provider":"p","instances":[
			{"attributes":{"name":"edge-new"}},{"deposed":"00000001","attributes":{"name":"edge-old"}}]}]}`)
	_, err := s.Put(ctx, alice, k, "", b, nil)
	require.NoError(t, err)

	identity := func(view, where string, args ...any) string {
		var got sql.NullString
		require.NoError(t, admin.QueryRowContext(ctx, "SELECT TO_JSON(IDENTIFYING_ATTRIBUTES) FROM "+inSchema(view)+" WHERE "+where, args...).Scan(&got))
		return got.String
	}
	assert.JSONEq(t, `{"name":"orders"}`, identity("CURRENT_INSTANCES", "STATE_KEY = ? AND ADDRESS = 'db.main'", k))
	assert.JSONEq(t, `{"name":"orders"}`, identity("GRAPH_NODES", "ID = ? AND LEVEL = 'resource'", k+"#db.main"))
	assert.Empty(t, identity("GRAPH_NODES", "ID = ? AND LEVEL = 'resource'", k+"#web.pool"), "two Instances, so no single identity")
	assert.JSONEq(t, `{"name":"web-1"}`, identity("GRAPH_NODES", "ID = ? AND LEVEL = 'instance'", k+"#web.pool[1]#instance"))
	assert.JSONEq(t, `{"name":"edge-new"}`, identity("GRAPH_NODES", "ID = ? AND LEVEL = 'resource'", k+"#lb.edge"),
		"a deposed object doesn't count, so the current one's attributes show")

	var leaks int
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT COUNT_IF(TO_JSON(IDENTIFYING_ATTRIBUTES) ILIKE '%SECRET%') FROM "+
		inSchema("GRAPH_NODES")+" WHERE STATE_KEY = ?", k).Scan(&leaks))
	assert.Zero(t, leaks)
}

// TestOutputsAndLinksBetweenStates writes a state real Terraform produced while
// reading another snowstate state, before and after that state exists.
func TestOutputsAndLinksBetweenStates(t *testing.T) {
	ctx := context.Background()
	app, err := os.ReadFile(filepath.Join(repoRoot(t), "pkg", "snowstate", "inventory", "testdata", "remote-terraform.json"))
	require.NoError(t, err)
	s := newService(t, newStore(t))
	k := key(t)
	const target = "platform/net-terraform/prod"
	_, err = s.Put(ctx, alice, k, "", app, nil)
	require.NoError(t, err)

	var typ string
	var sensitive bool
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT TYPE, SENSITIVE FROM "+inSchema("CURRENT_OUTPUTS")+
		" WHERE STATE_KEY = ? AND NAME = 'db_password'", k).Scan(&typ, &sensitive))
	assert.Equal(t, `"string"`, typ)
	assert.True(t, sensitive)

	exists := func() bool {
		var e bool
		require.NoError(t, admin.QueryRowContext(ctx, "SELECT TARGET_IN_GRAPH FROM "+inSchema("CURRENT_STATE_LINKS")+
			" WHERE STATE_KEY = ? AND TARGET_KEY = ?", k, target).Scan(&e))
		return e
	}
	assert.False(t, exists())

	nodes, edges := graph(t, k, "resource", "")
	assert.Contains(t, nodes, node{ID: "#output.db_password", Label: "db_password", Kind: "output", Parent: ""})
	assert.Contains(t, edges, edge{Source: "", Target: "#output.db_password", Kind: "contains"})
	placeholder := "#state:" + target
	assert.Contains(t, edges, edge{Source: "#data.terraform_remote_state.net", Target: placeholder, Kind: "reads state", Dangling: true})
	assert.Contains(t, nodes, node{ID: placeholder, Label: target, Kind: "missing"}, "the placeholder belongs to the reader")

	// A target that exists but has no Inventory still has no node to end at.
	_, err = s.Put(ctx, alice, target, "", []byte(`{"serial":1,"lineage":"l","encrypted_data":"AAAA","encryption_version":"v0"}`), nil)
	require.NoError(t, err)
	assert.False(t, exists(), "an encrypted target isn't in the graph")
	_, edges = graph(t, k, "resource", "")
	assert.Contains(t, edges, edge{Source: "#data.terraform_remote_state.net", Target: placeholder, Kind: "reads state", Dangling: true})

	// Two states reading the same missing state get a placeholder each.
	other := key(t)
	_, err = s.Put(ctx, alice, other, "", app, nil)
	require.NoError(t, err)
	var ids, distinct int
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT COUNT(ID), COUNT(DISTINCT ID) FROM "+inSchema("GRAPH_NODES")+
		" WHERE LEVEL = 'resource' AND STATE_KEY IN (?, ?)", k, other).Scan(&ids, &distinct))
	assert.Equal(t, ids, distinct, "node IDs stay unique across a whole-estate query")
	var missing int

	_, err = s.Put(ctx, alice, target, "", body(2), nil)
	require.NoError(t, err)
	assert.True(t, exists())
	_, edges = graph(t, k, "instance", "")
	assert.Contains(t, edges, edge{Source: "#data.terraform_remote_state.net#instance", Target: target, Kind: "reads state"})
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+inSchema("GRAPH_NODES")+
		" WHERE STATE_KEY = ? AND KIND = 'missing'", k).Scan(&missing))
	assert.Zero(t, missing)
	var targetNodes int
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+inSchema("GRAPH_NODES")+
		" WHERE STATE_KEY = ? AND ID = ? AND KIND = 'state'", target, target).Scan(&targetNodes))
	assert.Equal(t, 2, targetNodes, "the edge now ends at the real state's node")

	var leaks int
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT (SELECT COUNT_IF(TO_JSON(OBJECT_CONSTRUCT(*)) ILIKE '%SECRET%') FROM "+inSchema("STATE_OUTPUTS")+
		" WHERE STATE_KEY = ?) + (SELECT COUNT_IF(TO_JSON(OBJECT_CONSTRUCT(*)) ILIKE '%SECRET%' OR TO_JSON(OBJECT_CONSTRUCT(*)) ILIKE '%127.0.0.1%') FROM "+
		inSchema("STATE_LINKS")+" WHERE STATE_KEY = ?)", k, k).Scan(&leaks))
	assert.Zero(t, leaks)
}
