# A stand-in cloud network built from terraform_data, so applies are free and
# instant but the state has the shape of a real one: for_each/count
# instances, a dependency chain, and outputs other states read.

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

locals {
  name = "core-${var.env}"
}

resource "terraform_data" "vpc" {
  input = { name = local.name, cidr = var.cidr }
}

resource "terraform_data" "public_subnet" {
  for_each   = toset(var.azs)
  input      = { name = "${local.name}-public-${each.key}", az = each.key }
  depends_on = [terraform_data.vpc]
}

resource "terraform_data" "private_subnet" {
  for_each   = toset(var.azs)
  input      = { name = "${local.name}-private-${each.key}", az = each.key }
  depends_on = [terraform_data.vpc]
}

resource "terraform_data" "nat_gateway" {
  count      = var.nat_per_az ? length(var.azs) : 1
  input      = { name = "${local.name}-nat-${count.index}" }
  depends_on = [terraform_data.public_subnet]
}

resource "terraform_data" "route_table" {
  for_each   = terraform_data.private_subnet
  input      = { name = "${each.value.input.name}-rt" }
  depends_on = [terraform_data.nat_gateway]
}

resource "terraform_data" "flow_log" {
  count      = var.flow_logs ? 1 : 0
  input      = { name = "${local.name}-flow-logs" }
  depends_on = [terraform_data.vpc]
}

output "vpc_name" { value = terraform_data.vpc.input.name }
output "private_subnets" { value = [for s in terraform_data.private_subnet : s.input.name] }
