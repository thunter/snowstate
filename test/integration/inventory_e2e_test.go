//go:build integration

package integration

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thunter/snowstate/pkg/snowstate/ids"
)

const fullStack = `terraform {
  backend "http" {}
}

variable "db_password" {
  type      = string
  sensitive = true
}

module "net" {
  source = "./net"
}

data "terraform_remote_state" "shared" {
  backend = "local"
  config = {
    path = "${path.module}/shared.tfstate"
  }
}

resource "terraform_data" "db" {
  input = var.db_password
}

resource "terraform_data" "app" {
  input = [module.net.subnets, data.terraform_remote_state.shared.outputs.region]
}

output "subnets" {
  value = module.net.subnets
}

output "db_password" {
  value     = var.db_password
  sensitive = true
}
`

const netModule = `resource "terraform_data" "subnet" {
  count = 2
  input = "subnet-${count.index}"
}

output "subnets" {
  value = terraform_data.subnet[*].output
}
`

const sharedState = `{"version":4,"terraform_version":"1.17.1","serial":1,"lineage":"shared","outputs":{"region":{"value":"nz","type":"string"}},"resources":[]}`

// TestTheWholeInventoryFromRealTerraform has real Terraform and OpenTofu write
// a small stack through the sidecar, then checks every Inventory and graph
// view describes it, and that its sensitive value is in none of them.
func TestTheWholeInventoryFromRealTerraform(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	s := newService(t, st)
	bin := buildBinary(t)

	for name, client := range clientBinaries(t) {
		t.Run(name, func(t *testing.T) {
			k := "it/full/" + name + "/" + ids.V4()[:8]
			secret := "SECRET-" + strings.ReplaceAll(ids.V4(), "-", "")
			dir := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "net"), 0o700))
			for file, src := range map[string]string{"main.tf": fullStack, "net/main.tf": netModule, "shared.tfstate": sharedState} {
				require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(src), 0o600))
			}
			run := func(args ...string) {
				t.Helper()
				c := exec.Command(bin, append([]string{"exec", "--key", k, "--", client}, args...)...)
				c.Dir = dir
				c.Env = append(snowEnv(), "TF_IN_AUTOMATION=1", "TF_INPUT=0", "CHECKPOINT_DISABLE=1", "TF_VAR_db_password="+secret)
				out, err := c.CombinedOutput()
				require.NoError(t, err, "%s\n%s", strings.Join(args, " "), out)
			}
			run("init", "-input=false")
			run("apply", "-auto-approve", "-input=false")

			blob, err := s.Get(ctx, alice, k)
			require.NoError(t, err)
			// A boolean, so a failure never prints the state body.
			require.True(t, strings.Contains(string(blob.Body), secret), "the state itself holds the secret, so the check below means something")

			// Instances, with module, count and the data source.
			assert.Equal(t, []string{
				"data.terraform_remote_state.shared | data |  | ",
				"module.net.terraform_data.subnet[0] | managed | module.net | 0",
				"module.net.terraform_data.subnet[1] | managed | module.net | 1",
				"terraform_data.app | managed |  | ",
				"terraform_data.db | managed |  | ",
			}, currentInstances(t, k))

			var count int
			require.NoError(t, admin.QueryRowContext(ctx, "SELECT INSTANCE_COUNT FROM "+inSchema("STATE_RESOURCES")+
				" WHERE STATE_KEY = ? AND MODULE = 'module.net' AND RESOURCE_NAME = 'subnet'", k).Scan(&count))
			assert.Equal(t, 2, count)

			var sensitive bool
			require.NoError(t, admin.QueryRowContext(ctx, "SELECT SENSITIVE FROM "+inSchema("CURRENT_OUTPUTS")+
				" WHERE STATE_KEY = ? AND NAME = 'db_password'", k).Scan(&sensitive))
			assert.True(t, sensitive)
			var outputs int
			require.NoError(t, admin.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+inSchema("CURRENT_OUTPUTS")+" WHERE STATE_KEY = ?", k).Scan(&outputs))
			assert.Equal(t, 2, outputs)

			var backend string
			var inGraph bool
			require.NoError(t, admin.QueryRowContext(ctx, "SELECT BACKEND, TARGET_IN_GRAPH FROM "+inSchema("CURRENT_STATE_LINKS")+
				" WHERE STATE_KEY = ?", k).Scan(&backend, &inGraph))
			assert.Equal(t, "local", backend)
			assert.False(t, inGraph)

			var graphStates, provenance int
			require.NoError(t, admin.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+inSchema("GRAPH_STATES")+" WHERE STATE_KEY = ?", k).Scan(&graphStates))
			assert.Equal(t, 1, graphStates)
			require.NoError(t, admin.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+inSchema("VERSION_PROVENANCE")+
				" WHERE STATE_KEY = ? AND IS_CURRENT", k).Scan(&provenance))
			assert.Equal(t, 1, provenance)

			for _, level := range []string{"resource", "instance"} {
				nodes, edges := graph(t, k, level, "")
				assertEveryEdgeHasBothEnds(t, nodes, edges)
				history, historyEdges := graph(t, k, level, blob.VersionID)
				assert.Equal(t, nodes, history, "the history view has the current version too")
				assert.Equal(t, edges, historyEdges)
				app, subnet := "#terraform_data.app", "#module.net.terraform_data.subnet"
				if level == "instance" {
					app += "#instance"
					subnet += "[0]#instance"
				}
				assert.Contains(t, edges, edge{Source: app, Target: subnet, Kind: "dependency"}, level)
				assert.Contains(t, nodes, node{ID: "#module.net", Label: "net", Kind: "module"})
				assert.Contains(t, nodes, node{ID: "#data.terraform_remote_state.shared", Label: "data.terraform_remote_state.shared", Kind: "data source"})
				assert.Contains(t, nodes, node{ID: "#output.db_password", Label: "db_password", Kind: "output"})
			}

			// The secret is in no view and no Inventory table.
			for _, view := range append(append([]string{}, readerViews...),
				"STATE_INSTANCES", "STATE_DEPENDENCIES", "STATE_MODULES", "STATE_OUTPUTS", "STATE_LINKS") {
				var rows, leaks int
				require.NoError(t, admin.QueryRowContext(ctx, "SELECT COUNT(*), COALESCE(COUNT_IF(CONTAINS(OBJECT_CONSTRUCT_KEEP_NULL(*)::VARCHAR, ?)), 0) FROM "+
					inSchema(view)+" WHERE STATE_KEY = ?", secret, k).Scan(&rows, &leaks), view)
				if view != "LOCK_SUMMARY" { // the apply's lock is released; TestExplorerViews checks a held one
					assert.Positive(t, rows, "%s has rows for the state, so it was really checked", view)
				}
				assert.Zero(t, leaks, "the secret reached %s", view)
			}
		})
	}
}

// currentInstances lists a state's current Instances as "address | mode |
// module | index key".
func currentInstances(t *testing.T, k string) []string {
	t.Helper()
	rows, err := admin.QueryContext(context.Background(), "SELECT ADDRESS, MODE, COALESCE(MODULE, ''), COALESCE(INDEX_KEY, '') FROM "+
		inSchema("CURRENT_INSTANCES")+" WHERE STATE_KEY = ? ORDER BY ADDRESS", k)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var address, mode, module, index string
		require.NoError(t, rows.Scan(&address, &mode, &module, &index))
		out = append(out, strings.Join([]string{address, mode, module, index}, " | "))
	}
	require.NoError(t, rows.Err())
	return out
}
