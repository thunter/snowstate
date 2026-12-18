# Explorer's build access is the account owner's choice

On SAR, Snowflake builds Explorer remotely from its source. That build already reaches npm. If it can't reach PyPI, or
the owner requires an internal mirror, it needs an external access integration (`build_eai`). We decided that snowstate
never creates that integration, and that the Seed doesn't gain `CREATE INTEGRATION`. That privilege covers every kind of
integration, security integrations (SAML, OAuth, SCIM) included, so a role holding it can change how the whole account
signs in. Organisations also differ on which hosts they allow. When an integration is needed,
`snowstate seed --explorer-build` prints a narrow one for the owner to review and run, the same print-review-run pattern
as the Seed, and `install --explorer --build-integration <name>` uses it.

## Considered options

- **Grant `CREATE INTEGRATION` to the Seed role.** Rejected: far broader than one network path needs, and every existing
  account's admin would have to run the Seed again.
- **Have snowstate create the integration.** Rejected: snowstate would need account-level rights that it otherwise never
  holds.
- **Ship Explorer prebuilt, with its dependencies installed, so the build needs no network.** Rejected: SAR documents no
  way to ship installed dependencies, its remote build reinstalls them, and the compiled packages would have to match a
  CPU type SAR doesn't document.
