terraform {
  backend "http" {}
}

variable "env" { type = string }
variable "databases" { type = map(set(string)) }
variable "warehouses" { type = map(string) }
# Base URL and password of the snowstate sidecar running this apply, so the
# remote state below is read through snowstate too. The password is a
# per-run loopback secret. It is deliberately not marked sensitive: snowstate
# skips state links whose config is sensitive.
variable "ss_base" { type = string }
variable "ss_password" { type = string }

data "terraform_remote_state" "rbac" {
  backend = "http"
  config = {
    address  = "${var.ss_base}/v1/states/platform/rbac/prod"
    username = "sidecar"
    password = var.ss_password
  }
}

module "warehouse" {
  source     = "../../modules/warehouse"
  env        = var.env
  databases  = var.databases
  warehouses = var.warehouses
  owner_role = data.terraform_remote_state.rbac.outputs.functional_roles[0]
}

output "schemas" { value = module.warehouse.schemas }
output "warehouses" { value = module.warehouse.warehouses }
