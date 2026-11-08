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
// it, a module repeated with for_each (one key holds a dot), a data source, and
// a resource that depends on the repeated module and the data source.
var wantFixture = []store.Instance{
	inst("data.terraform_remote_state.other", "data", "terraform_remote_state", "other", "", "", ""),
	inst("terraform_data.after_zone", "managed", "terraform_data", "after_zone", "", "", ""),
	inst("terraform_data.counted[0]", "managed", "terraform_data", "counted", "", "0", ""),
	inst("terraform_data.counted[1]", "managed", "terraform_data", "counted", "", "1", "tainted"),
	inst(`terraform_data.keyed["blue"]`, "managed", "terraform_data", "keyed", "", `"blue"`, ""),
	inst(`terraform_data.keyed["green"]`, "managed", "terraform_data", "keyed", "", `"green"`, ""),
	inst("terraform_data.single", "managed", "terraform_data", "single", "", "", ""),
	inst("module.net.terraform_data.subnet", "managed", "terraform_data", "subnet", "module.net", "", ""),
	inst("module.net.module.inner.terraform_data.route", "managed", "terraform_data", "route", "module.net.module.inner", "", ""),
	inst(`module.zone["a.b"].terraform_data.route`, "managed", "terraform_data", "route", `module.zone["a.b"]`, "", ""),
	inst(`module.zone["c"].terraform_data.route`, "managed", "terraform_data", "route", `module.zone["c"]`, "", ""),
}

// inst fills in the two derived addresses from the expected values, written
// out by hand below for the cases that differ.
func inst(address, mode, typ, name, module, key, status string) store.Instance {
	i := store.Instance{Address: address, Mode: mode, Type: typ, Name: name, Module: module, Provider: builtin, IndexKey: key, Status: status}
	i.Resource, i.ConfigAddress = address, address
	if key != "" {
		i.Resource = address[:len(address)-len(key)-2]
		i.ConfigAddress = i.Resource
	}
	return i
}

func init() {
	// A repeated module's Instances keep the module's key in their Resource
	// address, but not in their configuration address, which is what
	// Terraform records in a dependency.
	wantFixture[9].Resource, wantFixture[9].ConfigAddress = `module.zone["a.b"].terraform_data.route`, "module.zone.terraform_data.route"
	wantFixture[10].Resource, wantFixture[10].ConfigAddress = `module.zone["c"].terraform_data.route`, "module.zone.terraform_data.route"
}

// A Dependency on the repeated module resolves to every copy, because the
// root module isn't inside either of them.
var wantDependencies = []store.Dependency{
	{From: "terraform_data.after_zone", FromResource: "terraform_data.after_zone", To: "data.terraform_remote_state.other",
		ToResource: "data.terraform_remote_state.other"},
	{From: "terraform_data.after_zone", FromResource: "terraform_data.after_zone", To: "module.zone.terraform_data.route",
		ToResource: `module.zone["a.b"].terraform_data.route`},
	{From: "terraform_data.after_zone", FromResource: "terraform_data.after_zone", To: "module.zone.terraform_data.route",
		ToResource: `module.zone["c"].terraform_data.route`},
	{From: "module.net.terraform_data.subnet", FromResource: "module.net.terraform_data.subnet", To: "terraform_data.single",
		ToResource: "terraform_data.single"},
}

var wantModules = []store.Module{
	{Path: "module.net", Name: "net"},
	{Path: "module.net.module.inner", Parent: "module.net", Name: "inner"},
	{Path: `module.zone["a.b"]`, Name: `zone["a.b"]`},
	{Path: `module.zone["c"]`, Name: `zone["c"]`},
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
			assert.Equal(t, wantDependencies, inv.Dependencies)
			assert.Equal(t, wantModules, inv.Modules)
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

func TestModulePathsSplitOnlyBetweenModules(t *testing.T) {
	tests := []struct {
		path string
		want []store.Module
	}{
		{"module.a", []store.Module{{Path: "module.a", Name: "a"}}},
		{`module.a["x.y"].module.b[2]`, []store.Module{
			{Path: `module.a["x.y"]`, Name: `a["x.y"]`},
			{Path: `module.a["x.y"].module.b[2]`, Parent: `module.a["x.y"]`, Name: "b[2]"},
		}},
		{`module.a["q\"].module.z"]`, []store.Module{{Path: `module.a["q\"].module.z"]`, Name: `a["q\"].module.z"]`}}},
	}
	for _, tc := range tests {
		t.Run(tc.path, func(t *testing.T) {
			assert.Equal(t, tc.want, modulesOf(tc.path))
		})
	}
}

func TestDependenciesFromDeposedObjectsAreLeftOut(t *testing.T) {
	body := []byte(`{"version":4,"serial":3,"lineage":"l","resources":[{"mode":"managed","type":"a","name":"b","provider":"p","instances":[
		{"dependencies":["x.y"]},
		{"deposed":"00000001","dependencies":["x.z"]}]}]}`)

	inv := Extract(body)

	assert.Equal(t, []store.Dependency{{From: "a.b", FromResource: "a.b", To: "x.y"}}, inv.Dependencies, "x.y doesn't exist, so it has no ToResource")
}

func TestADependencyInsideARepeatedModuleStaysInItsCopy(t *testing.T) {
	body := []byte(`{"version":4,"serial":1,"lineage":"l","resources":[
		{"module":"module.zone[\"a\"]","mode":"managed","type":"t","name":"x","provider":"p","instances":[{"dependencies":["module.zone.t.y"]}]},
		{"module":"module.zone[\"a\"]","mode":"managed","type":"t","name":"y","provider":"p","instances":[{}]},
		{"module":"module.zone[\"b\"]","mode":"managed","type":"t","name":"y","provider":"p","instances":[{}]}]}`)

	inv := Extract(body)

	assert.Equal(t, []store.Dependency{{From: `module.zone["a"].t.x`, FromResource: `module.zone["a"].t.x`,
		To: "module.zone.t.y", ToResource: `module.zone["a"].t.y`}}, inv.Dependencies)
}

func TestATargetWithOnlyADeposedObjectStillExists(t *testing.T) {
	body := []byte(`{"version":4,"serial":1,"lineage":"l","resources":[
		{"mode":"managed","type":"t","name":"x","provider":"p","instances":[{"dependencies":["t.y"]}]},
		{"mode":"managed","type":"t","name":"y","provider":"p","instances":[{"deposed":"00000001"}]}]}`)

	inv := Extract(body)

	require.Len(t, inv.Dependencies, 1)
	assert.Equal(t, "t.y", inv.Dependencies[0].ToResource)
}

func TestRulesVersionCountsDependencies(t *testing.T) {
	assert.Equal(t, 2, RulesVersion, "Dependencies and modules changed what extraction captures")
}
