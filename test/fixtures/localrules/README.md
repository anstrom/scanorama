# Local rule samples

Synthetic data for the clients of `services.LocalRuleService` and `services.RuleContributionService`. All names,
addresses and IDs are made up; only the product IDs come from the bundled catalog.

| File | Content |
|------|---------|
| `inventory.json` | Stored evidence by host ID, as a `RuleEvidenceReader` returns it |
| `administrator-rules.json`, `private-rules.json` | `products.d/rules.json` of each layer |
| `list.json`, `preview.json`, `model-table-preview.json`, `lookup.json`, `contribution.json` | The responses of the services for this data |

`list.json` shows a reader with saving disabled and leaves out bundled products that no rule overrides.
Timestamps and the preview handle are fixed.
Revisions, versions and hashes depend on the whole bundled catalog, so placeholders such as `sample-version` take
their place.

`TestLocalRuleSamples` in `internal/services` compares the responses. After an intended change, record them again:

```bash
UPDATE_LOCAL_RULE_SAMPLES=1 go test ./internal/services -run 'TestLocal(RuleSamples|ModelTablePreviewSample)'
```
