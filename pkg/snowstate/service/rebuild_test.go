package service

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thunter/snowstate/pkg/snowstate/inventory"
	"github.com/thunter/snowstate/pkg/snowstate/store"
	"github.com/thunter/snowstate/pkg/snowstate/store/memory"
)

func vpcState(serial int, name string) []byte {
	return fmt.Appendf(nil, `{"version":4,"serial":%d,"lineage":"line-1","resources":[{"mode":"managed",`+
		`"type":"aws_vpc","name":"main","provider":"p","instances":[{"attributes":{"id":"vpc-1","name":%q}}]}]}`, serial, name)
}

// writtenWithoutInventory writes states the way snowstate did before Inventory existed.
func writtenWithoutInventory(t *testing.T, st *memory.Store, key string, bodies ...[]byte) []*Version {
	t.Helper()
	old := New(Options{Store: st, InlineMaxBytes: 8 << 20, InventoryDisabled: true})
	t.Cleanup(old.Close)
	var out []*Version
	for _, b := range bodies {
		v, err := old.Put(context.Background(), alice, key, "", b, nil)
		require.NoError(t, err)
		out = append(out, v)
	}
	return out
}

func TestRebuildBuildsInventoryForCurrentVersions(t *testing.T) {
	s, st := newSvc(t)
	ctx := context.Background()
	vs := writtenWithoutInventory(t, st, testKey, vpcState(1, "old"), vpcState(2, "new"))

	r, err := s.RebuildInventory(ctx, alice, RebuildOptions{})
	require.NoError(t, err)
	assert.Equal(t, RebuildReport{Built: 1}, *r)

	current, err := st.GetVersion(ctx, testKey, vs[1].ID)
	require.NoError(t, err)
	require.NotNil(t, current.Inventory)
	assert.Equal(t, store.InventoryExtracted, current.Inventory.Status)
	assert.Equal(t, `5:["arn","fully_qualified_name","name","self_link"]`, current.Inventory.Rules)
	assert.Equal(t, map[string]string{"name": "new"}, current.Inventory.Instances[0].Identifying)

	history, err := st.GetVersion(ctx, testKey, vs[0].ID)
	require.NoError(t, err)
	assert.Nil(t, history.Inventory, "history is left alone without --all-versions")
}

func TestRebuildCoversHistoryWithAllVersions(t *testing.T) {
	s, st := newSvc(t)
	ctx := context.Background()
	vs := writtenWithoutInventory(t, st, testKey, vpcState(1, "old"), vpcState(2, "new"))

	r, err := s.RebuildInventory(ctx, alice, RebuildOptions{AllVersions: true})
	require.NoError(t, err)
	assert.Equal(t, RebuildReport{Built: 2}, *r)

	history, err := st.GetVersion(ctx, testKey, vs[0].ID)
	require.NoError(t, err)
	require.NotNil(t, history.Inventory)
	assert.Equal(t, map[string]string{"name": "old"}, history.Inventory.Instances[0].Identifying)
}

func TestRebuildSkipsVersionsBuiltWithTheCurrentRules(t *testing.T) {
	s, st := newSvc(t)
	ctx := context.Background()
	writtenWithoutInventory(t, st, testKey, vpcState(1, "a"))
	_, err := s.Put(ctx, alice, "team/other", "", vpcState(1, "b"), nil)
	require.NoError(t, err)

	r, err := s.RebuildInventory(ctx, alice, RebuildOptions{AllVersions: true})
	require.NoError(t, err)
	assert.Equal(t, RebuildReport{Built: 1, UpToDate: 1}, *r)

	again, err := s.RebuildInventory(ctx, alice, RebuildOptions{AllVersions: true})
	require.NoError(t, err)
	assert.Equal(t, RebuildReport{UpToDate: 2}, *again)
}

func TestRebuildAppliesChangedRules(t *testing.T) {
	s, st := newSvc(t)
	ctx := context.Background()
	v, err := s.Put(ctx, alice, testKey, "", vpcState(1, "a"), nil)
	require.NoError(t, err)

	rules := inventory.Rules{IdentityAttributes: []string{"id"}}
	later := New(Options{Store: st, InlineMaxBytes: 8 << 20, InventoryRules: &rules})
	t.Cleanup(later.Close)
	r, err := later.RebuildInventory(ctx, alice, RebuildOptions{})
	require.NoError(t, err)
	assert.Equal(t, RebuildReport{Built: 1}, *r)

	saved, err := st.GetVersion(ctx, testKey, v.ID)
	require.NoError(t, err)
	assert.Equal(t, `5:["id"]`, saved.Inventory.Rules)
	assert.Equal(t, map[string]string{"id": "vpc-1"}, saved.Inventory.Instances[0].Identifying)
}

func TestRebuildIsLimitedToAPrefix(t *testing.T) {
	s, st := newSvc(t)
	ctx := context.Background()
	inside := writtenWithoutInventory(t, st, "team/net", vpcState(1, "a"))
	outside := writtenWithoutInventory(t, st, "other/net", vpcState(1, "b"))

	r, err := s.RebuildInventory(ctx, alice, RebuildOptions{Prefix: "team"})
	require.NoError(t, err)
	assert.Equal(t, RebuildReport{Built: 1}, *r)

	got, err := st.GetVersion(ctx, "team/net", inside[0].ID)
	require.NoError(t, err)
	assert.NotNil(t, got.Inventory)
	got, err = st.GetVersion(ctx, "other/net", outside[0].ID)
	require.NoError(t, err)
	assert.Nil(t, got.Inventory)
}

func TestRebuildCountsStatesItCannotExtract(t *testing.T) {
	s, st := newSvc(t)
	ctx := context.Background()
	writtenWithoutInventory(t, st, testKey, []byte(`{"serial":1,"lineage":"line-1","encrypted_data":"AAAA","encryption_version":"v0"}`))

	r, err := s.RebuildInventory(ctx, alice, RebuildOptions{})
	require.NoError(t, err)
	assert.Equal(t, RebuildReport{Skipped: 1}, *r)

	again, err := s.RebuildInventory(ctx, alice, RebuildOptions{})
	require.NoError(t, err)
	assert.Equal(t, RebuildReport{UpToDate: 1}, *again, "a skip is recorded with the rules, so it isn't retried until they change")
}

func TestRebuildRefusesWhileInventoryIsOff(t *testing.T) {
	s, _ := newSvc(t, func(o *Options) { o.InventoryDisabled = true })
	_, err := s.RebuildInventory(context.Background(), alice, RebuildOptions{})
	assert.ErrorContains(t, err, "inventory.enabled")
}

func TestRebuildIsAudited(t *testing.T) {
	s, st := newSvc(t)
	writtenWithoutInventory(t, st, "team/net", vpcState(1, "a"))
	_, err := s.RebuildInventory(context.Background(), alice, RebuildOptions{Prefix: "team", AllVersions: true})
	require.NoError(t, err)
	s.FlushAudit()
	e := auditFor(st, store.ActionInventoryRebuild)
	require.NotNil(t, e)
	assert.Equal(t, map[string]any{"prefix": "team", "all_versions": true, "built": 1, "skipped": 0, "up_to_date": 0, "failed": 0}, e.Detail)
}

func TestRebuildCarriesOnPastAVersionItCannotRead(t *testing.T) {
	s, st := newSvc(t)
	ctx := context.Background()
	staged := New(Options{Store: st, InlineMaxBytes: 1, InventoryDisabled: true})
	t.Cleanup(staged.Close)
	broken, err := staged.Put(ctx, alice, "a/broken", "", vpcState(1, "a"), nil)
	require.NoError(t, err)
	stored, err := st.GetVersion(ctx, "a/broken", broken.ID)
	require.NoError(t, err)
	require.NoError(t, st.RemoveBlob(ctx, "a/broken", stored.StagePath))
	writtenWithoutInventory(t, st, "b/fine", vpcState(1, "b"))

	r, err := s.RebuildInventory(ctx, alice, RebuildOptions{})
	require.Error(t, err)
	assert.ErrorContains(t, err, "a/broken")
	assert.Equal(t, RebuildReport{Built: 1, Failed: 1}, *r)
	s.FlushAudit()
	assert.NotNil(t, auditFor(st, store.ActionInventoryRebuild), "a run with failures is still audited")
}

func TestRebuildLeavesOutStatesThePrincipalCannotAdminister(t *testing.T) {
	s, st := newSvc(t, func(o *Options) { o.Authorizer = onlyProject{"a"} })
	writtenWithoutInventory(t, st, "a/allowed", vpcState(1, "a"))
	writtenWithoutInventory(t, st, "b/denied", vpcState(1, "b"))

	r, err := s.RebuildInventory(context.Background(), alice, RebuildOptions{})
	require.NoError(t, err)
	assert.Equal(t, RebuildReport{Built: 1}, *r)
}

// refusingStore is a store whose role may read but not replace Inventory.
type refusingStore struct{ *memory.Store }

func (r refusingStore) InTx(context.Context, string, func(store.Tx) error) error {
	return fmt.Errorf("%w: insufficient privileges", store.ErrForbidden)
}

func TestRebuildStopsAtOnceWhenSnowflakeRefuses(t *testing.T) {
	st := memory.MustNew()
	writtenWithoutInventory(t, st, "a/one", vpcState(1, "a"))
	writtenWithoutInventory(t, st, "b/two", vpcState(1, "b"))
	s := New(Options{Store: refusingStore{st}, InlineMaxBytes: 8 << 20})
	t.Cleanup(s.Close)

	r, err := s.RebuildInventory(context.Background(), alice, RebuildOptions{})
	require.ErrorIs(t, err, store.ErrForbidden)
	assert.Equal(t, RebuildReport{Failed: 1}, *r, "every other version would be refused too")
}
