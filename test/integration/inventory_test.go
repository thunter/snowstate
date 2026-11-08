//go:build integration

package integration

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thunter/snowstate/pkg/snowstate/ids"
	"github.com/thunter/snowstate/pkg/snowstate/inventory"
	"github.com/thunter/snowstate/pkg/snowstate/service"
	"github.com/thunter/snowstate/pkg/snowstate/store"
)

func inSchema(view string) string {
	return fmt.Sprintf("%s.%s.%s", os.Getenv("SNOWSTATE_IT_DATABASE"), schema, view)
}

// TestInventoryIsStoredOnWrite writes a state real Terraform produced, inline
// and in the stage, and reads it back through the views alone.
func TestInventoryIsStoredOnWrite(t *testing.T) {
	ctx := context.Background()
	fixture, err := os.ReadFile(filepath.Join(repoRoot(t), "pkg", "snowstate", "inventory", "testdata", "terraform-state.json"))
	require.NoError(t, err)

	for _, tc := range storageCases() {
		t.Run(tc.name, func(t *testing.T) {
			st := newStore(t)
			s := newService(t, st, func(o *service.Options) { o.InlineMaxBytes = tc.inline })
			k := key(t)
			v, err := s.Put(ctx, alice, k, "", fixture, nil)
			require.NoError(t, err)
			require.Equal(t, tc.want, v.Storage)

			var n int
			require.NoError(t, admin.QueryRowContext(ctx,
				"SELECT COUNT(*) FROM "+inSchema("CURRENT_INSTANCES")+" WHERE STATE_KEY = ?", k).Scan(&n))
			assert.Equal(t, 11, n)

			var status string
			require.NoError(t, admin.QueryRowContext(ctx, "SELECT STATUS FROM "+inSchema("CURRENT_INSTANCES")+
				" WHERE STATE_KEY = ? AND ADDRESS = 'terraform_data.counted[1]'", k).Scan(&status))
			assert.Equal(t, "tainted", status)

			var module string
			var count int
			require.NoError(t, admin.QueryRowContext(ctx, "SELECT MODULE, INSTANCE_COUNT FROM "+inSchema("STATE_RESOURCES")+
				" WHERE STATE_KEY = ? AND RESOURCE_NAME = 'subnet'", k).Scan(&module, &count))
			assert.Equal(t, "module.net", module)
			assert.Equal(t, 1, count)
			require.NoError(t, admin.QueryRowContext(ctx,
				"SELECT COUNT(*) FROM "+inSchema("STATE_RESOURCES")+" WHERE STATE_KEY = ?", k).Scan(&n))
			assert.Equal(t, 9, n, "a stage-stored state is listed too")
		})
	}
}

func TestStateResourcesKeepsItsColumns(t *testing.T) {
	newStore(t)
	rows, err := admin.QueryContext(context.Background(), "SELECT * FROM "+inSchema("STATE_RESOURCES")+" LIMIT 0")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	require.NoError(t, err)
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"STATE_KEY", "PROJECT", "VERSION_ID", "SERIAL", "MODE", "RESOURCE_TYPE", "RESOURCE_NAME",
		"MODULE", "PROVIDER", "INSTANCE_COUNT"}, cols)
}

func TestAnUnreadableStateIsSavedWithItsInventorySkipped(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	s := newService(t, st)
	k := key(t)
	encrypted := []byte(`{"serial":1,"lineage":"l","encrypted_data":"AAAA","encryption_version":"v0"}`)
	v, err := s.Put(ctx, alice, k, "", encrypted, nil)
	require.NoError(t, err)

	var status, reason string
	var rows int
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT INVENTORY_STATUS, INVENTORY_REASON, INVENTORY_ROWS FROM "+
		inSchema("STATE_VERSIONS")+" WHERE VERSION_ID = ?", v.ID).Scan(&status, &reason, &rows))
	assert.Equal(t, store.InventorySkipped, status)
	assert.Contains(t, reason, "encrypted")
	assert.Zero(t, rows)
}

// A version written before Inventory existed has none, and STATE_RESOURCES
// still lists it by parsing the body, until a rebuild.
func TestAVersionWithoutInventoryIsStillListed(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	k := key(t)
	b := body(1)
	v := &store.Version{ID: ids.V7(), Key: k, Serial: 1, Lineage: "l-1", MD5: "00", SizeBytes: int64(len(b)),
		Storage: store.StorageInline}
	require.NoError(t, st.InTx(ctx, k, func(tx store.Tx) error {
		v.Content, _ = compressForTest(b)
		if err := tx.InsertVersion(ctx, v); err != nil {
			return err
		}
		return tx.PutState(ctx, &store.StateMeta{Key: k, Project: "it", CurrentVersionID: v.ID, Serial: 1, Lineage: "l-1", MD5: "00", SizeBytes: v.SizeBytes})
	}))

	var rType string
	require.NoError(t, admin.QueryRowContext(ctx,
		"SELECT RESOURCE_TYPE FROM "+inSchema("STATE_RESOURCES")+" WHERE STATE_KEY = ?", k).Scan(&rType))
	assert.Equal(t, "aws_s3_bucket", rType)
}

func TestNoAttributeValueReachesTheInventory(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	s := newService(t, st)
	k := key(t)
	_, err := s.Put(ctx, alice, k, "", body(1), nil) // its only attribute is "secret": "nope"
	require.NoError(t, err)

	var rows, leaks int
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT COUNT(*), COUNT_IF(j ILIKE '%nope%') FROM"+
		" (SELECT TO_JSON(OBJECT_CONSTRUCT(*)) AS j FROM "+inSchema("STATE_INSTANCES")+" WHERE STATE_KEY = ?)", k).Scan(&rows, &leaks))
	assert.Equal(t, 1, rows, "the instance is there")
	assert.Zero(t, leaks)
}

// compressForTest stores inline content the way the service does, as zlib,
// which is what the view's DECOMPRESS_STRING reads.
func compressForTest(b []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	if _, err := w.Write(b); err != nil {
		return nil, err
	}
	err := w.Close()
	return buf.Bytes(), err
}

// A value too long for a fixed-width column must not fail the state write.
func TestALongForEachKeyDoesNotFailTheWrite(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	s := newService(t, st)
	k := key(t)
	long := strings.Repeat("k", 20000)
	b := []byte(`{"version":4,"serial":1,"lineage":"l","resources":[{"module":"module.` + strings.Repeat("deep.module.", 500) + `x",` +
		`"mode":"managed","type":"t","name":"n","provider":"p","instances":[{"index_key":"` + long + `","attributes":{}}]}]}`)
	_, err := s.Put(ctx, alice, k, "", b, nil)
	require.NoError(t, err)

	var n int
	require.NoError(t, admin.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM "+inSchema("CURRENT_INSTANCES")+" WHERE STATE_KEY = ?", k).Scan(&n))
	assert.Equal(t, 1, n)
}

func TestGCRemovesInventoryWithItsVersion(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	s := newService(t, st, func(o *service.Options) { o.Retention.KeepVersions = 1 })
	k := key(t)
	for serial := 1; serial <= 3; serial++ {
		withGraph := fmt.Sprintf(`{"version":4,"serial":%d,"lineage":"l","resources":[
			{"module":"module.m","mode":"managed","type":"t","name":"a","provider":"p","instances":[{"dependencies":["module.m.t.b"]}]},
			{"module":"module.m","mode":"managed","type":"t","name":"b","provider":"p","instances":[{}]},
			{"mode":"data","type":"terraform_remote_state","name":"net","provider":"p","instances":[{"attributes":{"backend":"s3"}}]}],
			"outputs":{"o":{"value":"v","type":"string"}}}`, serial)
		_, err := s.Put(ctx, alice, k, "", []byte(withGraph), nil)
		require.NoError(t, err)
	}
	_, err := s.GC(ctx, alice, false)
	require.NoError(t, err)

	var versions int
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+inSchema("STATE_VERSIONS")+" WHERE STATE_KEY = ?", k).Scan(&versions))
	assert.Equal(t, 1, versions)
	for _, table := range []string{"STATE_INSTANCES", "STATE_DEPENDENCIES", "STATE_MODULES", "STATE_OUTPUTS", "STATE_LINKS"} {
		var kept int
		require.NoError(t, admin.QueryRowContext(ctx, "SELECT COUNT(DISTINCT VERSION_ID) FROM "+inSchema(table)+" WHERE STATE_KEY = ?", k).Scan(&kept))
		assert.Equal(t, 1, kept, "no %s rows are left for removed versions", table)
	}
}

func TestProvenanceIsReadableThroughItsView(t *testing.T) {
	uncommittedTrue := true
	ctx := context.Background()
	want := &store.Provenance{Source: store.ProvenanceGitHubActions, RepositoryURL: "https://github.com/org/infra",
		Commit: "abc123", Ref: "refs/heads/main", Uncommitted: &uncommittedTrue, RunURL: "https://github.com/org/infra/actions/runs/42/attempts/1",
		ModulePath: "stacks/net"}
	s := newService(t, newStore(t), func(o *service.Options) { o.Provenance = want })
	k := key(t)
	_, err := s.Put(ctx, alice, k, "", body(1), nil)
	require.NoError(t, err)
	_, err = s.Put(ctx, alice, k, "", body(2), nil)
	require.NoError(t, err)

	var source, repo, commit, ref, run, module string
	var uncommitted bool
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT PROVENANCE_SOURCE, REPOSITORY_URL, COMMIT_SHA, GIT_REF, UNCOMMITTED_CHANGES, RUN_URL, MODULE_PATH FROM "+
		inSchema("VERSION_PROVENANCE")+" WHERE STATE_KEY = ? AND IS_CURRENT", k).Scan(&source, &repo, &commit, &ref, &uncommitted, &run, &module))
	assert.Equal(t, *want, store.Provenance{Source: source, RepositoryURL: repo, Commit: commit, Ref: ref, Uncommitted: &uncommitted, RunURL: run, ModulePath: module})

	var versions int
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+inSchema("VERSION_PROVENANCE")+" WHERE STATE_KEY = ?", k).Scan(&versions))
	assert.Equal(t, 2, versions, "every version, not just the current one")
}

// TestARestoreCopiesInventoryOnSnowflake restores a version under different
// rules and checks its Inventory is the source's, not one built again.
func TestARestoreCopiesInventoryOnSnowflake(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	s := newService(t, st)
	k := key(t)
	first := []byte(`{"version":4,"serial":1,"lineage":"l","resources":[
		{"mode":"managed","type":"t","name":"a","provider":"p","instances":[{"attributes":{"id":"a-1","name":"a-name"},"dependencies":["t.b"]}]},
		{"mode":"managed","type":"t","name":"b","provider":"p","instances":[{}]},
		{"module":"module.m","mode":"data","type":"terraform_remote_state","name":"net","provider":"p","instances":[{"attributes":{
			"backend":"http","config":{"value":{"address":"https://snowstate.example/v1/states/team/net"},"type":["object",{"address":"string"}]}}}]}],
		"outputs":{"o":{"value":"v","type":"string"}}}`)
	v1, err := s.Put(ctx, alice, k, "", first, nil)
	require.NoError(t, err)
	_, err = s.Put(ctx, alice, k, "", body(2), nil)
	require.NoError(t, err)

	rules := inventory.Rules{IdentityAttributes: []string{"id"}}
	later := newService(t, st, func(o *service.Options) { o.InventoryRules = &rules })
	restored, err := later.Restore(ctx, alice, k, v1.ID, false)
	require.NoError(t, err)

	header := func(id string) (status, fingerprint string, rows int) {
		require.NoError(t, admin.QueryRowContext(ctx, "SELECT INVENTORY_STATUS, INVENTORY_RULES, INVENTORY_ROWS FROM "+inSchema("STATE_VERSIONS")+
			" WHERE VERSION_ID = ?", id).Scan(&status, &fingerprint, &rows))
		return
	}
	status, fingerprint, rows := header(restored.ID)
	assert.Equal(t, store.InventoryExtracted, status)
	assert.Equal(t, `5:["arn","fully_qualified_name","name","self_link"]`, fingerprint)
	_, _, sourceRows := header(v1.ID)
	assert.Equal(t, sourceRows, rows)

	var identity string
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT IDENTIFYING_ATTRIBUTES FROM "+inSchema("CURRENT_INSTANCES")+
		" WHERE STATE_KEY = ? AND ADDRESS = 't.a'", k).Scan(&identity))
	assert.JSONEq(t, `{"name":"a-name"}`, identity)
	for _, table := range []string{"STATE_INSTANCES", "STATE_DEPENDENCIES", "STATE_MODULES", "STATE_OUTPUTS", "STATE_LINKS"} {
		var copied, source int
		require.NoError(t, admin.QueryRowContext(ctx, "SELECT COUNT(CASE WHEN VERSION_ID = ? THEN 1 END), COUNT(CASE WHEN VERSION_ID = ? THEN 1 END) FROM "+inSchema(table)+
			" WHERE STATE_KEY = ?", restored.ID, v1.ID, k).Scan(&copied, &source))
		assert.Positive(t, source, table)
		assert.Equal(t, source, copied, table)
	}

	var source, by, from string
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT PROVENANCE_SOURCE, CREATED_BY, RESTORED_FROM FROM "+inSchema("VERSION_PROVENANCE")+
		" WHERE STATE_KEY = ? AND IS_CURRENT", k).Scan(&source, &by, &from))
	assert.Equal(t, []string{store.ProvenanceRestore, alice.Name, v1.ID}, []string{source, by, from})
}

// TestRebuildFillsInVersionsWrittenBeforeInventory writes versions with
// extraction off, as before Inventory existed, then rebuilds them.
func TestRebuildFillsInVersionsWrittenBeforeInventory(t *testing.T) {
	ctx := context.Background()
	fixture, err := os.ReadFile(filepath.Join(repoRoot(t), "pkg", "snowstate", "inventory", "testdata", "terraform-state.json"))
	require.NoError(t, err)
	st := newStore(t)
	before := newService(t, st, func(o *service.Options) { o.InventoryDisabled = true })
	k := key(t)
	_, err = before.Put(ctx, alice, k, "", body(1), nil)
	require.NoError(t, err)
	_, err = before.Put(ctx, alice, k, "", fixture, nil)
	require.NoError(t, err)

	instances := func() int {
		var n int
		require.NoError(t, admin.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM "+inSchema("CURRENT_INSTANCES")+" WHERE STATE_KEY = ?", k).Scan(&n))
		return n
	}
	require.Zero(t, instances())

	s := newService(t, st)
	r, err := s.RebuildInventory(ctx, alice, service.RebuildOptions{Prefix: k})
	require.NoError(t, err)
	assert.Equal(t, service.RebuildReport{Built: 1}, *r)
	assert.Equal(t, 11, instances())
	var nodes int
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+inSchema("GRAPH_NODES")+
		" WHERE STATE_KEY = ? AND KIND = 'instance'", k).Scan(&nodes))
	assert.Positive(t, nodes)

	r, err = s.RebuildInventory(ctx, alice, service.RebuildOptions{Prefix: k, AllVersions: true})
	require.NoError(t, err)
	assert.Equal(t, service.RebuildReport{Built: 1, UpToDate: 1}, *r, "only the history version is left to build")

	r, err = s.RebuildInventory(ctx, alice, service.RebuildOptions{Prefix: k, AllVersions: true})
	require.NoError(t, err)
	assert.Equal(t, service.RebuildReport{UpToDate: 2}, *r)

	// A rule change replaces the rows rather than adding to them.
	rules := inventory.Rules{IdentityAttributes: []string{"id"}}
	changed := newService(t, st, func(o *service.Options) { o.InventoryRules = &rules })
	r, err = changed.RebuildInventory(ctx, alice, service.RebuildOptions{Prefix: k})
	require.NoError(t, err)
	assert.Equal(t, service.RebuildReport{Built: 1}, *r)
	assert.Equal(t, 11, instances(), "the old rows are gone, not doubled")
	var fingerprint string
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT v.INVENTORY_RULES FROM "+inSchema("STATE_VERSIONS")+
		" v JOIN "+inSchema("STATES")+" s ON s.CURRENT_VERSION_ID = v.VERSION_ID WHERE s.STATE_KEY = ?", k).Scan(&fingerprint))
	assert.Equal(t, `5:["id"]`, fingerprint)
}
