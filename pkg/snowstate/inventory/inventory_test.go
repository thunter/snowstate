package inventory

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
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

			inv := Extract(body, DefaultRules())

			assert.Equal(t, store.InventoryExtracted, inv.Status)
			assert.Empty(t, inv.Reason)
			assert.Equal(t, DefaultRules().Fingerprint(), inv.Rules)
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

	inv := Extract(body, DefaultRules())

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
			inv := Extract([]byte(tc.body), DefaultRules())

			assert.Equal(t, store.InventorySkipped, inv.Status)
			assert.Contains(t, inv.Reason, tc.reason)
			assert.Empty(t, inv.Instances)
			assert.Equal(t, DefaultRules().Fingerprint(), inv.Rules)
		})
	}
}

func TestAnEmptyStateHasNoInstances(t *testing.T) {
	inv := Extract([]byte(`{"version":4,"serial":1,"lineage":"l","resources":[]}`), DefaultRules())
	assert.Equal(t, store.InventoryExtracted, inv.Status)
	assert.Empty(t, inv.Instances)
}

func TestNoUnlistedAttributeValueIsCaptured(t *testing.T) {
	body := []byte(`{"version":4,"serial":1,"lineage":"l","resources":[{"mode":"managed","type":"random_password","name":"db",
		"provider":"provider[\"registry.terraform.io/hashicorp/random\"]","instances":[
		{"attributes":{"id":"none","result":"hunter2-SECRET"},"sensitive_attributes":[[{"type":"get_attr","value":"result"}]]}]}]}`)

	inv := Extract(body, DefaultRules())

	require.Len(t, inv.Instances, 1)
	assert.NotContains(t, fmt.Sprintf("%+v", inv), "hunter2-SECRET")
}

func TestASkipReasonNeverQuotesTheState(t *testing.T) {
	inv := Extract([]byte(`{"version":4,"serial":1,"lineage":"l","resources":[{"name":"p@ssw0rd-SECRET`), DefaultRules())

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

	inv := Extract(body, DefaultRules())

	assert.Equal(t, []store.Dependency{{From: "a.b", FromResource: "a.b", To: "x.y"}}, inv.Dependencies, "x.y doesn't exist, so it has no ToResource")
}

func TestADependencyInsideARepeatedModuleStaysInItsCopy(t *testing.T) {
	body := []byte(`{"version":4,"serial":1,"lineage":"l","resources":[
		{"module":"module.zone[\"a\"]","mode":"managed","type":"t","name":"x","provider":"p","instances":[{"dependencies":["module.zone.t.y"]}]},
		{"module":"module.zone[\"a\"]","mode":"managed","type":"t","name":"y","provider":"p","instances":[{}]},
		{"module":"module.zone[\"b\"]","mode":"managed","type":"t","name":"y","provider":"p","instances":[{}]}]}`)

	inv := Extract(body, DefaultRules())

	assert.Equal(t, []store.Dependency{{From: `module.zone["a"].t.x`, FromResource: `module.zone["a"].t.x`,
		To: "module.zone.t.y", ToResource: `module.zone["a"].t.y`}}, inv.Dependencies)
}

func TestATargetWithOnlyADeposedObjectStillExists(t *testing.T) {
	body := []byte(`{"version":4,"serial":1,"lineage":"l","resources":[
		{"mode":"managed","type":"t","name":"x","provider":"p","instances":[{"dependencies":["t.y"]}]},
		{"mode":"managed","type":"t","name":"y","provider":"p","instances":[{"deposed":"00000001"}]}]}`)

	inv := Extract(body, DefaultRules())

	require.Len(t, inv.Dependencies, 1)
	assert.Equal(t, "t.y", inv.Dependencies[0].ToResource)
}

func TestRulesFingerprintFollowsTheCodeAndTheAllowlist(t *testing.T) {
	assert.Equal(t, `5:["arn","fully_qualified_name","name","self_link"]`, DefaultRules().Fingerprint())
	assert.Equal(t, DefaultRules().Fingerprint(),
		Rules{IdentityAttributes: []string{"self_link", "name", "arn", "fully_qualified_name"}}.Fingerprint(), "order doesn't matter")
	assert.Equal(t, `5:[]`, Rules{}.Fingerprint())
	assert.Equal(t, `5:["id","name"]`, Rules{IdentityAttributes: []string{"name", "id", "name"}}.Fingerprint())
	assert.NotEqual(t, Rules{IdentityAttributes: []string{"a,b"}}.Fingerprint(), Rules{IdentityAttributes: []string{"a", "b"}}.Fingerprint(),
		"different lists must never share a fingerprint")
}

func identifyingOf(t *testing.T, attributes, sensitive string, rules Rules) map[string]string {
	t.Helper()
	extra := ""
	if sensitive != "" {
		extra = `,"sensitive_attributes":` + sensitive
	}
	body := []byte(`{"version":4,"serial":1,"lineage":"l","resources":[{"mode":"managed","type":"t","name":"x","provider":"p",` +
		`"instances":[{"attributes":` + attributes + extra + `}]}]}`)
	inv := Extract(body, rules)
	require.Equal(t, store.InventoryExtracted, inv.Status, inv.Reason)
	require.Len(t, inv.Instances, 1)
	return inv.Instances[0].Identifying
}

func TestIdentityKeepsAllowlistedStringsOnly(t *testing.T) {
	long := strings.Repeat("a", 257)
	edge := strings.Repeat("é", 256) // 256 characters, 512 bytes
	got := identifyingOf(t, `{"id":"AKIAEXAMPLE","name":"web","arn":"arn:aws:x","fully_qualified_name":"`+edge+`",
		"self_link":"`+long+`","password":"hunter2","tags":{"name":"no"}}`, "", DefaultRules())

	assert.Equal(t, map[string]string{"name": "web", "arn": "arn:aws:x", "fully_qualified_name": edge}, got,
		"id is off by default, self_link is over 256 characters, and the limit counts characters, not bytes")
}

func TestIdentitySkipsNonStrings(t *testing.T) {
	got := identifyingOf(t, `{"name":42,"arn":null,"self_link":["x"]}`, "", DefaultRules())
	assert.Empty(t, got)
}

func TestIdentityNeverKeepsWhatTheStateMarksSensitive(t *testing.T) {
	rules := Rules{IdentityAttributes: []string{"name", "password"}}
	tests := []struct{ name, sensitive string }{
		{"paths of steps", `[[{"type":"get_attr","value":"password"}],[{"type":"get_attr","value":"name"}]]`},
		{"bare steps", `[{"type":"get_attr","value":"password"},{"type":"get_attr","value":"name"}]`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := identifyingOf(t, `{"name":"web","password":"hunter2"}`, tc.sensitive, rules)
			assert.Empty(t, got)
		})
	}
}

func TestUnreadableSensitiveMarkingsKeepNothing(t *testing.T) {
	got := identifyingOf(t, `{"name":"web"}`, `"surprise"`, DefaultRules())
	assert.Empty(t, got, "when we can't tell what is sensitive, nothing is kept")
}

func TestAnEmptyAllowlistKeepsNoIdentity(t *testing.T) {
	got := identifyingOf(t, `{"name":"web","arn":"arn:aws:x"}`, "", Rules{})
	assert.Empty(t, got)
}

func TestIdentityFromRealStates(t *testing.T) {
	body, err := os.ReadFile("testdata/terraform-state.json")
	require.NoError(t, err)

	inv := Extract(body, Rules{IdentityAttributes: []string{"id"}})

	for _, i := range inv.Instances {
		if i.Mode == "managed" {
			assert.Regexp(t, `^[0-9a-f-]{36}$`, i.Identifying["id"], i.Address)
		}
	}
	assert.Empty(t, Extract(body, DefaultRules()).Instances[1].Identifying, "terraform_data has none of the default attributes")
}

func TestAnEmptySensitivePathMeansTheWholeObject(t *testing.T) {
	for _, sensitive := range []string{`[[]]`, `[null]`} {
		got := identifyingOf(t, `{"name":"web"}`, sensitive, DefaultRules())
		assert.Empty(t, got, sensitive)
	}
}

// TestRealSensitiveStatesLeakNothing uses states real Terraform and OpenTofu
// wrote for a random_password, a tls_private_key and a sensitive input. The
// secret values were replaced with SECRET- markers before the files were
// committed; the sensitive markings are exactly as the tools wrote them.
func TestRealSensitiveStatesLeakNothing(t *testing.T) {
	for _, file := range []string{"sensitive-terraform.json", "sensitive-tofu.json"} {
		t.Run(file, func(t *testing.T) {
			body, err := os.ReadFile("testdata/" + file)
			require.NoError(t, err)
			require.Contains(t, string(body), "SECRET-", "the fixture holds the markers")

			var every []string
			var s struct {
				Resources []struct {
					Instances []struct {
						Attributes map[string]json.RawMessage `json:"attributes"`
					} `json:"instances"`
				} `json:"resources"`
			}
			require.NoError(t, json.Unmarshal(body, &s))
			for _, r := range s.Resources {
				for _, i := range r.Instances {
					for name := range i.Attributes {
						every = append(every, name)
					}
				}
			}

			inv := Extract(body, Rules{IdentityAttributes: every})

			out, err := json.Marshal(inv)
			require.NoError(t, err)
			assert.NotContains(t, string(out), "SECRET", "an allowlist naming every attribute still keeps nothing sensitive")
			assert.Contains(t, inv.Instances[0].Identifying, "id", "non-sensitive values are still kept")
		})
	}
}

// TestOutputsAndLinksFromRealStates uses states real Terraform and OpenTofu
// wrote while reading another state from a snowstate server over the http
// backend, with a username and password in the config, and a local one.
func TestOutputsAndLinksFromRealStates(t *testing.T) {
	for _, tool := range []string{"terraform", "tofu"} {
		t.Run(tool, func(t *testing.T) {
			body, err := os.ReadFile("testdata/remote-" + tool + ".json")
			require.NoError(t, err)

			inv := Extract(body, DefaultRules())

			assert.Equal(t, []store.Output{
				{Name: "db_password", Type: `"string"`, Sensitive: true},
				{Name: "endpoints", Type: `["tuple",["string","string"]]`},
			}, inv.Outputs)
			assert.Equal(t, []store.StateLink{
				{From: "data.terraform_remote_state.legacy", FromResource: "data.terraform_remote_state.legacy", Backend: "local"},
				{From: "data.terraform_remote_state.net", FromResource: "data.terraform_remote_state.net", Backend: "http",
					TargetKey: "platform/net-" + tool + "/prod"},
			}, inv.StateLinks)

			everything := Extract(body, Rules{IdentityAttributes: []string{"config", "password", "address", "outputs", "backend"}})
			out, err := json.Marshal(everything)
			require.NoError(t, err)
			assert.NotContains(t, string(out), "SECRET", "no output value or backend password, whatever the allowlist")
			assert.NotContains(t, string(out), "127.0.0.1", "the address itself isn't kept, only the state key")
		})
	}
}

func TestStateKeysFromBackendAddresses(t *testing.T) {
	tests := []struct{ address, want string }{
		{"https://snowstate.example.com/v1/states/platform/net/prod", "platform/net/prod"},
		{"https://user:pw@snowstate.example.com/v1/states/platform/net/prod?x=1", "platform/net/prod"},
		{"https://snowstate.example.com/base/v1/states/a/b/", "a/b"},
		{"https://snowstate.example.com/v1/states/a%2Fb/c", ""},
		{"https://example.com/terraform/state/prod", ""},
		{"https://snowstate.example.com/v1/states/../../etc", ""},
		{"not a url %%", ""},
	}
	for _, tc := range tests {
		t.Run(tc.address, func(t *testing.T) {
			assert.Equal(t, tc.want, stateKeyFromAddress(tc.address))
		})
	}
}

func TestALinkWithSensitiveConfigKeepsOnlyTheBackend(t *testing.T) {
	body := []byte(`{"version":4,"serial":1,"lineage":"l","resources":[{"mode":"data","type":"terraform_remote_state","name":"net",
		"provider":"p","instances":[{"attributes":{"backend":"http","config":{"value":{"address":"https://s/v1/states/a/b"}}},
		"sensitive_attributes":[[{"type":"get_attr","value":"config"}]]}]}]}`)

	inv := Extract(body, DefaultRules())

	assert.Equal(t, []store.StateLink{{From: "data.terraform_remote_state.net", FromResource: "data.terraform_remote_state.net", Backend: "http"}},
		inv.StateLinks)
}

func TestALinkKeepsNothingWhenTheBackendCantBeTrusted(t *testing.T) {
	tests := []struct{ name, sensitive string }{
		{"backend marked sensitive", `[[{"type":"get_attr","value":"backend"}]]`},
		{"markings unreadable", `"surprise"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"version":4,"serial":1,"lineage":"l","resources":[{"mode":"data","type":"terraform_remote_state","name":"net",
				"provider":"p","instances":[{"attributes":{"backend":"http","config":{"value":{"address":"https://s/v1/states/a/b"}}},
				"sensitive_attributes":` + tc.sensitive + `}]}]}`)

			inv := Extract(body, DefaultRules())

			assert.Equal(t, []store.StateLink{{From: "data.terraform_remote_state.net", FromResource: "data.terraform_remote_state.net"}},
				inv.StateLinks)
		})
	}
}
