# Databases, schemas and warehouses for a data platform environment.

variable "env" { type = string }
# database => schemas
variable "databases" { type = map(set(string)) }
variable "warehouses" { type = map(string) } # name => size
variable "owner_role" { type = string }

resource "terraform_data" "database" {
  for_each = var.databases
  input    = { name = upper("${each.key}_${var.env}"), owner = var.owner_role }
}

locals {
  schemas = merge([
    for db, schemas in var.databases : { for s in schemas : "${db}.${s}" => { db = db, schema = s } }
  ]...)
}

resource "terraform_data" "schema" {
  for_each = local.schemas
  input = {
    name = upper("${terraform_data.database[each.value.db].input.name}.${each.value.schema}")
  }
}

resource "terraform_data" "warehouse" {
  for_each = var.warehouses
  input    = { name = upper("${each.key}_${var.env}_WH"), size = each.value }
}

output "schemas" { value = [for s in terraform_data.schema : s.input.name] }
output "warehouses" { value = [for w in terraform_data.warehouse : w.input.name] }
