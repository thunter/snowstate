# snowstate

snowstate is a Terraform and OpenTofu state backend that keeps state, version history, locks and an audit trail in Snowflake.

## Language

### Setting up

**Seed**:
The one-time manual step that creates the narrow identity Terraform starts from, before anything else exists.
_Avoid_: Bootstrap (used too loosely for the whole install)

**Foundation**:
The Terraform-managed account-level objects an Install needs, such as its database, schema, warehouse, roles and grants.
_Avoid_: Bootstrap, infrastructure

**Install**:
One independent snowstate deployment in a Snowflake account, identified by its database name. An account can hold several.
_Avoid_: Deployment, environment, instance (an Instance is something a Resource manages)

### Inventory

**Inventory**:
The safe-to-share description of what a state version manages, kept so it can be queried without reading the state itself.
_Avoid_: Metadata, catalogue

**Resource**:
A resource or data block as Terraform records it in a state, identified by its address, such as `module.vpc.aws_subnet.a`.

**Instance**:
One real object a Resource manages or reads. A Resource has several when it is repeated, told apart by an index key.
_Avoid_: Object, item

**Dependency**:
A recorded link from an Instance to a Resource it relies on, which makes a state's contents a graph.
_Avoid_: Relationship, edge (in prose)

**State link**:
One state reading another's outputs, through Terraform's `terraform_remote_state`.
_Avoid_: Remote state, cross-stack reference

**Provenance**:
Where a state version came from: the repository, commit and run that wrote it, when they are known.
_Avoid_: Origin, lineage (Terraform already uses lineage for something else)

**Explorer**:
The read-only web UI over an Install's Inventory, history and locks. It sees only what the reader role sees, never state itself.
_Avoid_: Frontend, UI, dashboard, console
