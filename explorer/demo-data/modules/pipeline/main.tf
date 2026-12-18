# One ingestion pipeline: stage -> pipe -> table -> task.

variable "source_name" { type = string }
variable "target_schema" { type = string }
variable "subnet" { type = string }
variable "warehouse" { type = string }
variable "with_task" {
  type    = bool
  default = true
}

resource "terraform_data" "stage" {
  input = { name = upper("${var.target_schema}.${var.source_name}_STAGE"), subnet = var.subnet }
}

resource "terraform_data" "table" {
  input = { name = upper("${var.target_schema}.RAW_${var.source_name}") }
}

resource "terraform_data" "pipe" {
  input      = { name = upper("${var.target_schema}.${var.source_name}_PIPE") }
  depends_on = [terraform_data.stage, terraform_data.table]
}

resource "terraform_data" "task" {
  count      = var.with_task ? 1 : 0
  input      = { name = upper("${var.target_schema}.${var.source_name}_MERGE"), warehouse = var.warehouse }
  depends_on = [terraform_data.table]
}
