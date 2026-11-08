package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thunter/snowstate/pkg/snowstate/inventory"
	"github.com/thunter/snowstate/pkg/snowstate/store"
)

func TestAWriteSavesTheVersionsInventory(t *testing.T) {
	s, st := newSvc(t)
	ctx := context.Background()
	body := []byte(`{"version":4,"serial":1,"lineage":"line-1","resources":[{"mode":"managed","type":"aws_vpc","name":"main",
		"provider":"provider[\"registry.terraform.io/hashicorp/aws\"]","instances":[{"attributes":{"id":"vpc-1"}}]}]}`)

	v, err := s.Put(ctx, alice, testKey, "", body, nil)
	require.NoError(t, err)

	saved, err := st.GetVersion(ctx, testKey, v.ID)
	require.NoError(t, err)
	require.NotNil(t, saved.Inventory)
	assert.Equal(t, store.InventoryExtracted, saved.Inventory.Status)
	assert.Equal(t, []store.Instance{{
		Address: "aws_vpc.main", Resource: "aws_vpc.main", ConfigAddress: "aws_vpc.main", Mode: "managed", Type: "aws_vpc", Name: "main",
		Provider: `provider["registry.terraform.io/hashicorp/aws"]`,
	}}, saved.Inventory.Instances)
}

func TestAStateThatCantBeExtractedIsStillSaved(t *testing.T) {
	s, st := newSvc(t)
	ctx := context.Background()
	encrypted := []byte(`{"serial":1,"lineage":"line-1","encrypted_data":"AAAA","encryption_version":"v0"}`)

	v, err := s.Put(ctx, alice, testKey, "", encrypted, nil)
	require.NoError(t, err)

	saved, err := st.GetVersion(ctx, testKey, v.ID)
	require.NoError(t, err)
	require.NotNil(t, saved.Inventory)
	assert.Equal(t, store.InventorySkipped, saved.Inventory.Status)
	assert.Contains(t, saved.Inventory.Reason, "encrypted")

	blob, err := s.Get(ctx, alice, testKey)
	require.NoError(t, err)
	assert.Equal(t, encrypted, blob.Body)
}

func TestARestoreCarriesTheRestoredVersionsInventory(t *testing.T) {
	s, st := newSvc(t)
	ctx := context.Background()
	first := []byte(`{"version":4,"serial":1,"lineage":"line-1","resources":[{"mode":"managed","type":"aws_vpc","name":"main",
		"provider":"p","instances":[{"attributes":{}}]}]}`)
	v1, err := s.Put(ctx, alice, testKey, "", first, nil)
	require.NoError(t, err)
	_, err = s.Put(ctx, alice, testKey, "", stateBody(2), nil)
	require.NoError(t, err)

	restored, err := s.Restore(ctx, alice, testKey, v1.ID, false)
	require.NoError(t, err)

	saved, err := st.GetVersion(ctx, testKey, restored.ID)
	require.NoError(t, err)
	require.NotNil(t, saved.Inventory)
	require.Len(t, saved.Inventory.Instances, 1)
	assert.Equal(t, "aws_vpc.main", saved.Inventory.Instances[0].Address)
}

func TestTheConfiguredAllowlistIsUsed(t *testing.T) {
	rules := inventory.Rules{IdentityAttributes: []string{"id"}}
	s, st := newSvc(t, func(o *Options) { o.InventoryRules = &rules })
	ctx := context.Background()
	body := []byte(`{"version":4,"serial":1,"lineage":"line-1","resources":[{"mode":"managed","type":"aws_vpc","name":"main",
		"provider":"p","instances":[{"attributes":{"id":"vpc-1","name":"main-vpc"}}]}]}`)

	v, err := s.Put(ctx, alice, testKey, "", body, nil)
	require.NoError(t, err)

	saved, err := st.GetVersion(ctx, testKey, v.ID)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"id": "vpc-1"}, saved.Inventory.Instances[0].Identifying)
	assert.Equal(t, `5:["id"]`, saved.Inventory.Rules)
}

func TestSwitchingInventoryOffSavesVersionsAsBefore(t *testing.T) {
	s, st := newSvc(t, func(o *Options) { o.InventoryDisabled = true })
	ctx := context.Background()

	v, err := s.Put(ctx, alice, testKey, "", stateBody(1), nil)
	require.NoError(t, err)

	saved, err := st.GetVersion(ctx, testKey, v.ID)
	require.NoError(t, err)
	assert.Nil(t, saved.Inventory)
}

func TestAWriteRecordsItsProvenance(t *testing.T) {
	want := &store.Provenance{Source: store.ProvenanceGit, RepositoryURL: "https://example.com/org/infra.git", Commit: "abc", ModulePath: "stacks/net"}
	s, st := newSvc(t, func(o *Options) { o.Provenance = want })
	ctx := context.Background()

	v, err := s.Put(ctx, alice, testKey, "", stateBody(1), nil)
	require.NoError(t, err)

	saved, err := st.GetVersion(ctx, testKey, v.ID)
	require.NoError(t, err)
	assert.Equal(t, want, saved.Provenance)
}

func TestWithoutProvenanceNoneIsRecorded(t *testing.T) {
	s, st := newSvc(t)
	ctx := context.Background()
	v, err := s.Put(ctx, alice, testKey, "", stateBody(1), nil)
	require.NoError(t, err)
	saved, err := st.GetVersion(ctx, testKey, v.ID)
	require.NoError(t, err)
	assert.Nil(t, saved.Provenance)
}
