# Account roles and the grants between them, mirroring a Snowflake RBAC
# layout with terraform_data stand-ins.

variable "functional_roles" { type = set(string) }
variable "access_roles" { type = set(string) }
# functional role => access roles it inherits
variable "role_grants" { type = map(set(string)) }

resource "terraform_data" "access_role" {
  for_each = var.access_roles
  input    = { name = upper("AR_${each.key}") }
}

resource "terraform_data" "functional_role" {
  for_each = var.functional_roles
  input    = { name = upper("FR_${each.key}") }
}

locals {
  grants = merge([
    for fr, ars in var.role_grants : { for ar in ars : "${fr}->${ar}" => { fr = fr, ar = ar } }
  ]...)
}

resource "terraform_data" "role_grant" {
  for_each = local.grants
  input = {
    name = "${terraform_data.access_role[each.value.ar].input.name} TO ${terraform_data.functional_role[each.value.fr].input.name}"
  }
}

output "functional_roles" { value = [for r in terraform_data.functional_role : r.input.name] }
output "access_roles" { value = [for r in terraform_data.access_role : r.input.name] }
