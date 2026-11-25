terraform {
  backend "http" {}
}

variable "sources" { type = set(string) }
variable "tasks_enabled" {
  type    = bool
  default = true
}
variable "network_key" {
  type    = string
  default = "platform/network/prod"
}
variable "warehouse_key" {
  type    = string
  default = "data/warehouse/prod"
}
variable "ss_base" { type = string }
variable "ss_password" { type = string }

data "terraform_remote_state" "network" {
  backend = "http"
  config = {
    address  = "${var.ss_base}/v1/states/${var.network_key}"
    username = "sidecar"
    password = var.ss_password
  }
}

data "terraform_remote_state" "warehouse" {
  backend = "http"
  config = {
    address  = "${var.ss_base}/v1/states/${var.warehouse_key}"
    username = "sidecar"
    password = var.ss_password
  }
}

module "pipeline" {
  source        = "../../modules/pipeline"
  for_each      = var.sources
  source_name   = each.key
  target_schema = data.terraform_remote_state.warehouse.outputs.schemas[0]
  subnet        = data.terraform_remote_state.network.outputs.private_subnets[0]
  warehouse     = data.terraform_remote_state.warehouse.outputs.warehouses[0]
  with_task     = var.tasks_enabled
}

# A long-running one-off job. story.py kills the apply while this runs, to
# leave an abandoned lock behind for the UI to show.
variable "backfill" {
  type    = bool
  default = false
}

resource "terraform_data" "backfill" {
  count = var.backfill ? 1 : 0
  input = { name = "historical-backfill" }
  provisioner "local-exec" {
    command = "sleep 120"
  }
}

output "pipelines" { value = keys(module.pipeline) }
