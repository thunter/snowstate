package inventory

import (
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thunter/snowstate/pkg/snowstate/store"
)

const builtin = `provider["terraform.io/builtin/terraform"]`

// wantFixture is what the fixture stacks under testdata manage, written out by
// hand from the stack: a single resource, count, for_each with a tainted
// instance, a module that depends on a root resource, a module nested inside
// it, and a data source.
var wantFixture = []store.Instance{
	{Address: "data.terraform_remote_state.other", Mode: "data", Type: "terraform_remote_state", Name: "other", Provider: builtin},
	{Address: "terraform_data.counted[0]", Mode: "managed", Type: "terraform_data", Name: "counted", Provider: builtin, IndexKey: "0"},
	{Address: "terraform_data.counted[1]", Mode: "managed", Type: "terraform_data", Name: "counted", Provider: builtin, IndexKey: "1", Status: "tainted"},
	{Address: `terraform_data.keyed["blue"]`, Mode: "managed", Type: "terraform_data", Name: "keyed", Provider: builtin, IndexKey: `"blue"`},
	{Address: `terraform_data.keyed["green"]`, Mode: "managed", Type: "terraform_data", Name: "keyed", Provider: builtin, IndexKey: `"green"`},
	{Address: "terraform_data.single", Mode: "managed", Type: "terraform_data", Name: "single", Provider: builtin},
	{Address: "module.net.terraform_data.subnet", Mode: "managed", Type: "terraform_data", Name: "subnet", Module: "module.net", Provider: builtin},
	{Address: "module.net.module.inner.terraform_data.route", Mode: "managed", Type: "terraform_data", Name: "route", Module: "module.net.module.inner", Provider: builtin},
}

func TestExtractsInstancesFromRealStates(t *testing.T) {
	for _, file := range []string{"terraform-state.json", "tofu-state.json"} {
		t.Run(file, func(t *testing.T) {
			body, err := os.ReadFile("testdata/" + file)
			require.NoError(t, err)

			inv := Extract(body)

			assert.Equal(t, store.InventoryExtracted, inv.Status)
			assert.Empty(t, inv.Reason)
			assert.Equal(t, RulesVersion, inv.RulesVersion)
			assert.Equal(t, wantFixture, inv.Instances)
		})
	}
}

func TestDeposedObjectsAreTheirOwnInstances(t *testing.T) {
	body := []byte(`{"version":4,"serial":3,"lineage":"l","resources":[{"mode":"managed","type":"aws_instance","name":"web",
		"provider":"provider[\"registry.terraform.io/hashicorp/aws\"]","instances":[
		{"attributes":{"id":"i-new"}},
		{"deposed":"00000001","attributes":{"id":"i-old"}}]}]}`)

	inv := Extract(body)

	require.Equal(t, store.InventoryExtracted, inv.Status)
	require.Len(t, inv.Instances, 2)
	assert.Equal(t, "", inv.Instances[0].Status)
	assert.Equal(t, "deposed", inv.Instances[1].Status)
	assert.Equal(t, "aws_instance.web", inv.Instances[1].Address)
	assert.Equal(t, "00000001", inv.Instances[1].Deposed, "the deposed key tells it apart from the current object")
	assert.Empty(t, inv.Instances[0].Deposed)
}

func TestStatesThatCannotBeReadAreSkippedWithAReason(t *testing.T) {
	tests := []struct{ name, body, reason string }{
		{"encrypted by OpenTofu", `{"serial":1,"lineage":"l","encrypted_data":"AAAA","encryption_version":"v0"}`, "encrypted"},
		{"not JSON", `not json`, "not valid JSON"},
		{"older format", `{"version":3,"serial":1,"lineage":"l","modules":[]}`, "state format version 3 is not supported"},
		{"resources of the wrong shape", `{"version":4,"serial":1,"lineage":"l","resources":{"oops":true}}`, "not valid JSON"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inv := Extract([]byte(tc.body))

			assert.Equal(t, store.InventorySkipped, inv.Status)
			assert.Contains(t, inv.Reason, tc.reason)
			assert.Empty(t, inv.Instances)
			assert.Equal(t, RulesVersion, inv.RulesVersion)
		})
	}
}

func TestAnEmptyStateHasNoInstances(t *testing.T) {
	inv := Extract([]byte(`{"version":4,"serial":1,"lineage":"l","resources":[]}`))
	assert.Equal(t, store.InventoryExtracted, inv.Status)
	assert.Empty(t, inv.Instances)
}

func TestNoAttributeValueIsCaptured(t *testing.T) {
	body := []byte(`{"version":4,"serial":1,"lineage":"l","resources":[{"mode":"managed","type":"random_password","name":"db",
		"provider":"provider[\"registry.terraform.io/hashicorp/random\"]","instances":[
		{"attributes":{"id":"none","result":"hunter2-SECRET"},"sensitive_attributes":[[{"type":"get_attr","value":"result"}]]}]}]}`)

	inv := Extract(body)

	require.Len(t, inv.Instances, 1)
	assert.NotContains(t, fmt.Sprintf("%+v", inv), "hunter2-SECRET")
}

func TestASkipReasonNeverQuotesTheState(t *testing.T) {
	inv := Extract([]byte(`{"version":4,"serial":1,"lineage":"l","resources":[{"name":"p@ssw0rd-SECRET`))

	assert.Equal(t, store.InventorySkipped, inv.Status)
	assert.NotContains(t, inv.Reason, "SECRET")
	assert.NotContains(t, inv.Reason, "p@ss")
}
