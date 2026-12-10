## Summary
<!-- Customer-facing summary of what changed and why. Prefer a descriptive PR title (avoid "Release x.y.z").
This text helps reviewers verify the matching entry under `## Unreleased` in `CHANGELOG.md`, which feeds GitHub Releases for both this provider and `pydantic/pulumi-logfire`. -->

## Related Issue

Fixes # <!-- INSERT ISSUE NUMBER -->

## Upgrade notes
<!-- User actions required before or after upgrading. Cover any that apply (delete unused bullets):
- Minimum self-hosted Logfire release or Cloud plan requirements
- State or import considerations (e.g. `lifecycle { ignore_changes = [...] }`, ForceNew attributes)
- Required API key scopes
-->

### Deprecations
<!-- Attributes or resources deprecated in this change and the release that will remove them (leave empty or delete if none). -->

### Breaking changes
<!-- What breaks and how users migrate (leave empty or delete if none). -->

## Checklist
- [ ] Added a user-facing entry under `## Unreleased` in `CHANGELOG.md` (or N/A for CI/internal-only changes)
- [ ] Ran `make update-schema-lock` if adding a resource or additive schema attributes
- [ ] Ran `make generate && make fmt && make lint && make test`

<!-- heimdall_github_prtemplate:grc-pci_dss-2024-01-05 -->
## Rollback Plan

- [ ] If a change needs to be reverted, we will roll out an update to the code within 7 days.

## Changes to Security Controls

Are there any changes to security controls (access controls, encryption, logging) in this pull request? If so, explain.
