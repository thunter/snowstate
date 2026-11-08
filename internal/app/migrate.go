package app

import (
	"fmt"

	"github.com/thunter/snowstate/pkg/snowstate/store/snowflake"
)

// MigrateHint adds the fix to a migrate that Snowflake refused for lack of a
// privilege. Names vary between Installs, so it names the pattern rather than
// a role.
func MigrateHint(err error, role string) error {
	return adminRoleHint(err, role+" lacks a privilege migrate needs: run migrate as the Install's admin role, "+adminRoleName+
		". If it already is, check its grants on the schema: hybrid tables need CREATE HYBRID TABLE")
}

// RebuildHint adds the fix to an inventory rebuild that Snowflake refused for
// lack of a privilege. Only the admin role can read every state body and
// replace stored Inventory.
func RebuildHint(err error, role string) error {
	return adminRoleHint(err, role+" can't rebuild Inventory: it reads state bodies and replaces stored Inventory, so run it as "+
		"the Install's admin role, "+adminRoleName)
}

// adminRoleName names the admin role by its pattern, because names vary
// between Installs.
const adminRoleName = "<database>_ADMIN for a default Install"

// adminRoleHint adds fix to an error Snowflake raised for lack of a privilege.
func adminRoleHint(err error, fix string) error {
	if !snowflake.IsInsufficientPrivileges(err) {
		return err
	}
	return fmt.Errorf("%w\n%s", err, fix)
}
