terraform {
  backend "http" {}
}

variable "env" { type = string }
variable "cidr" { type = string }
variable "azs" { type = list(string) }
variable "nat_per_az" {
  type    = bool
  default = false
}
variable "flow_logs" {
  type    = bool
  default = false
}
# Injected by demo-data/story.py from the sidecar; unused here but declared so
# every stack accepts the same variables.
variable "ss_base" {
  type    = string
  default = ""
}
variable "ss_password" {
  type    = string
  default = ""
}

module "core" {
  source     = "../../modules/network"
  env        = var.env
  cidr       = var.cidr
  azs        = var.azs
  nat_per_az = var.nat_per_az
  flow_logs  = var.flow_logs
}

output "vpc_name" { value = module.core.vpc_name }
output "private_subnets" { value = module.core.private_subnets }
