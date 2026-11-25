terraform {
  backend "http" {}
}

variable "functional_roles" { type = set(string) }
variable "access_roles" { type = set(string) }
variable "role_grants" { type = map(set(string)) }
variable "ss_base" {
  type    = string
  default = ""
}
variable "ss_password" {
  type    = string
  default = ""
}

module "rbac" {
  source           = "../../modules/rbac"
  functional_roles = var.functional_roles
  access_roles     = var.access_roles
  role_grants      = var.role_grants
}

output "functional_roles" { value = module.rbac.functional_roles }
output "access_roles" { value = module.rbac.access_roles }
