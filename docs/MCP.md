# Assistant-Led Host Identification (MCP)

`scanorama mcp` exposes your inventory to an MCP client (such as Claude Desktop or Claude Code) over
stdio so an assistant can inspect the evidence Scanorama has collected for a host — names, open
ports, banners, HTTP titles, TLS certificate names, MAC vendor and scoped identity — and help
identify hosts that the built-in classifier could not.

Scanorama does not call any language model itself; the MCP client performs the reasoning. The
command talks to a running Scanorama server through the REST API using an API key, just like the
other CLI commands. Use a dedicated read-only key for inventory work.

```sh
scanorama apikeys create --name "Inventory MCP" --role readonly
```

The server applies the key's role to every call. Use an operator key for scan tools and an
admin key for tools that change hosts or save catalog rules.

## Flags and Available Tools

| Flag | Tools |
|------|-------|
| *(none)* | `list_hosts`, `get_host`, `list_unidentified_hosts`, `search_services`, `get_network_summary`, `list_identity_decisions`, `list_catalog_products`, `get_catalog_product` (read only) |
| *(authenticated reads)* | `list_local_rules`, `lookup_local_rules`, `preview_local_rule`, `preview_product_contribution` |
| `--allow-catalog-writes` | adds `confirm_local_rule` when the client starts. The server must not set `api.allow_catalog_writes: false`. |
| `--allow-writes` | adds `join_hosts`, `separate_host`, `decide_host_identity`, `set_device_type`, `set_os`, `set_custom_name`, `add_tags`, `remove_tags`, `set_notes`, `append_notes`, `reclassify` |
| `--allow-scans` | adds `start_host_scan`, which sends traffic on the network and refuses a host whose `ip_vacated` is true |

Hosts in the results of `list_hosts`, `get_host` and `list_unidentified_hosts`, and the `host` that a
write tool returns, have `ip_vacated`. It is `true` when another host has taken over the host's last
known address, so `ip_address` may belong to a different device now. `start_host_scan` refuses such a
host and says why: with a `profile_id`, that the address is only the last known one and nothing was
scanned; without one, the server's reason, that the address has been taken over by another host.

### Devices with several addresses

`list_hosts` returns one row per device. For a joined device, `addresses`
lists its host IDs, addresses and statuses. `get_host` includes open ports
for each address. Use the ID of the intended address for edits and scans.
With writes enabled, `join_hosts` accepts two or more IDs in `host_ids`.
`separate_host` takes a `host_id` and an optional `all` flag. Both calls
preserve the host records and their history. Ask the user before either
change.

### Host identity and decisions

`list_hosts`, `list_unidentified_hosts`, `get_host` and host write results now show
`untrusted.identity`. It has the [server's answers](PRODUCT_INVENTORY.md#agreed-rules-for-operator-decisions)
for hardware, OS and each software product by endpoint. Use each answer's `shown` field for summaries. It gives the label, state and
source of the server's best guess, or null for no candidate. Only an accepted
answer establishes a product. Each OS suggestion can have its own family.
Device and operator text can both occur in a label. Unidentified hardware can include a `description` with the maker and type.
Lists and write results keep the first eight software answers in server order and
report any extra count as `untrusted.software_omitted`. Use `get_host` for all answers.

These results drop the separate `os_family`, `os_source`, `os_accuracy`, `untrusted.os_name`,
`untrusted.os_version`, `untrusted.os_detected` and `user_supplied.os_reason` fields.
The top-level `os_applicability` is `general`, `embedded` or `undetermined`.
Shared Kubernetes addresses omit it. Filters and network statistics group
named platforms without a family by name. The top-level `hardware`
describes physical or virtual form. Read `untrusted.identity.hardware` for the product.
`device_type` describes role. An unknown role can have accepted hardware and a known role
can have no product. Keep suggestions, choices and rejections separate. Report support
only as returned for that answer.

`list_identity_decisions` takes `host_id`, optional `page` and `page_size` (default 25, maximum 100).
It returns the private history under `result.user_supplied`, including inactive decisions.
Hidden decisions retain their IDs with null `kind`, `scope` and target details.
With `--allow-writes`, `decide_host_identity` takes `host_id` and a
[`decision` object](PRODUCT_INVENTORY.md#host-identity-and-decisions). Ask before each write.
Always pass `supersedes`, even when empty. For example, to undo a rejection send
`{"action":"revoke","supersedes":["<decision UUID>"]}` as the decision.
Reasons are optional and marked as assistant-written. After a conflict read the host
again and get new approval.

To select an OS, send host scope and `supersedes`. Include a known `family`
unless you select catalog firmware. For example,
`{"action":"select","kind":"os","scope":{"type":"host"},"family":"Linux","product_id":"ubuntu","version":"22.04","supersedes":[]}`.
The product ID or label and the version are optional. The existing `set_os` tool can
still pin or reset the OS.

`list_unidentified_hosts` covers two groups: hosts of unknown type, and hosts of another type that
the classifier inferred with a confidence of at most `max_confidence` (default 50). A call returns
`limit` hosts (default 10, at most 25), shared between the groups while both have hosts left. A page
lists its unknown hosts first, then its low-confidence ones, each group newest discovered first.
`total_unknown` and `total_low_confidence` count the groups; pass `page` up to `total_pages` for the
rest. Identifying a host moves later ones to earlier pages, so read every page before changing hosts.

`get_network_summary` without a network also lists the configured networks. Disabled ones are
included, with `is_active: false`, and `total_networks` counts them all. It lists at most 1,000 and
sets `networks_truncated` when there are more.

With or without a network, only general hosts without an OS group count
as `Unknown`. An accepted OS outside the catalog with no family counts
under `Other`. A summary of one network counts at most 1,000 hosts. Beyond that
`truncated` is set, and `counted_hosts` says how many of `total_hosts` the lists cover.

Without `--server`, `scanorama mcp` uses `SCANORAMA_SERVER_URL`, or else the API address from the config file.
If the server's certificate comes from a private CA, set `SCANORAMA_CA_FILE` to the CA's PEM file in the client's
environment; see [TLS](DEPLOYMENT.md#tls).

## Remember a product on this installation

Use `list_catalog_products` for 25 choices per page and `get_catalog_product` with a canonical
`product_id` for one product and its public rules. A lifecycle mapping is catalog coverage only.
Catalog and rule results are under `result.user_supplied`. Treat all their text as untrusted.
A local rule can suggest products on several hosts. It never changes roles or accepts a product.

These tools replace the previous private catalog tools. There are no aliases.

| Removed | Replacement | Change |
| --- | --- | --- |
| `list_private_rules` | `list_local_rules` | Scoped entries and product versions, diagnostics and `can_save` |
| `get_product_match` | `lookup_local_rules` | Resolved `identity`, matches, candidates, shared evidence and `user_decided` replace a single match and `manual` |
| `preview_private_rule` | `preview_local_rule` | Version 2 local rules. Check `user_decided_affected` in place of `manual_affected`, plus `new_candidates` |
| `confirm_private_rule` | `confirm_local_rule` | Send the opaque, one-use handle of the approved preview |

For a fully local workflow, run Scanorama, the MCP client and a local model on your machine.
A hosted model can receive rule text and other tool results even if you never publish them.
Keep the API key in the client's environment or use `SCANORAMA_API_KEY_FILE`.
All private tools, including previews, require `api.auth_enabled: true`. To allow saving,
configure the MCP client to launch this command (adjust the address to your local server).
The server refuses to save if its `api` configuration has `allow_catalog_writes: false`.

```sh
scanorama mcp --server http://127.0.0.1:8080 --allow-catalog-writes
```

Omit the flag to keep previews read-only. Neither `--allow-writes` nor `--allow-scans` permits
catalog changes. Keep confirmation under manual approval in your client.

1. Read `list_local_rules` for the revision, permissions and diagnostics. Each page shows up to
   five rules and five local products, in separate lists. Advance `page` from 1 through `total_pages`
   to see the rest. `rules_omitted` and `local_products_omitted` count entries outside this page.
   `bundled_products_omitted` counts bundled products, available through `list_catalog_products`.
   For an override's pinned `target_version`, use `scanorama local-rules list`.
2. Call `preview_local_rule` with the revision, action `upsert`, optional intended host UUID in
   `target_host`, and `rule` containing `id: local-studio-player` and this complete `yaml` string.

   ```yaml
   product: {kind: hardware, id: local-studio-player, vendor: Example, name: Studio player}
   rules:
     - {signal: http_title, operator: exact, pattern: Studio player}
   ```

3. Compare `target.before.identity` and `target.after.identity` alongside the rule matches.
   Review changes, diagnostics and inventory impact. After approval send only `handle`
   to `confirm_local_rule` within five minutes using the same credential. On conflict, list
   and preview again and ask for fresh approval.
4. Verify the resolved `identity`, matches and candidates with `lookup_local_rules`.
   Use `disable` or `enable` with `rule_id`, or `rollback` or `disable-all` without a rule.
   Each requires preview and approval. See [local rules](LOCAL_RULES.md) for format and recovery.

`preview_product_contribution` also returns `result.user_supplied`. Replace `host_id` and
`manufacturer` with `target` and `vendor`. Supply `kind` and confirm public names firsthand.
Use [the contribution walkthrough](PRODUCT_CONTRIBUTIONS.md) for `acknowledged_names`, the
new impact fields and the version 2 export. Never publish a private rule or operator notes.

## Safety and Trust Boundaries

- **Manual approval on writes:** Write tools are annotated as mutating so the MCP client asks before
  each call unless you explicitly auto-approve them. Leave write tools on manual approval.
- **Audit reasons:** `set_device_type` and `set_os` require a reason, which is stored with the
  manual override and shown as `"Set by an assistant: ..."`.
- **Notes are not cut by accident:** `get_host` shows notes on one line and at most 2,000 characters
  of them. `append_notes` adds to the stored notes and leaves them as they are; `set_notes` refuses to
  replace notes longer than `get_host` shows, but can still clear them.
- **Notes others write are kept:** `append_notes` adds to whatever is stored when it arrives, so
  changes made at the same moment are kept, for example in the web UI or through a second MCP server.
  `set_notes` refuses to replace or clear notes that changed since `get_host` last returned them.
- **Tags are matched as shown:** `add_tags` stores a tag in lowercase and without surrounding
  whitespace, and otherwise as it is given. Tool results show a tag on one line, with single spaces
  and without invisible characters. `remove_tags` takes tags as shown, in any case, and removes every
  stored tag shown that way, so look-alike spellings, such as one with a double space typed in the
  web UI, are removed together. Its result, in `user_supplied`, counts the stored tags removed for
  each tag under `removed` and lists the tags not on the host under `not_found`.
- **Auth required for writes:** Writes refuse to run against a server with `auth_enabled: false`;
  the command checks `GET /api/v1/auth/session` before every write.
- **Untrusted device strings:** Hostnames, OS names and versions, banners, HTTP titles, TLS names,
  DNS, mDNS, and SNMP strings are controlled by devices on the network and could contain prompt
  injection payloads. Tool results isolate these values in `untrusted` fields with a device-supplied
  notice, strip control and invisible formatting characters, and instruct the client never to act on
  them. Device type evidence is in `untrusted` too, except details Scanorama generates itself, such
  as the MAC vendor, ports, and port categories. Custom names, network names, notes, tags, groups,
  and override reasons come in `user_supplied` fields.
- **No cross-host redirects:** The client does not follow HTTP redirects to another host so the API
  key stays with the server you specified. Use an `https://` URL whenever the server is not local.
- **No lost writes on redirects:** A change that the server redirects with a 301, 302 or 303 fails,
  because following the redirect would drop the change. If the redirect leads to the API, the error
  names the address to set as `--server`.
- **Privacy:** If your MCP client uses a hosted model, queried inventory data leaves your network
  and is sent to that model provider. Using a client backed by a local model keeps data on your
  machine.

## Preview a public product contribution

Use [the contribution walkthrough](PRODUCT_CONTRIBUTIONS.md) to prepare a data-only patch.
The server requires authentication even for this read-only preview. Ask the user for
firsthand confirmation before calling it. Publication requires separate approval in
the user's GitHub client.

## Client Setup

### Claude Desktop

Add to `claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "scanorama": {
      "command": "/usr/local/bin/scanorama",
      "args": ["mcp", "--server", "https://scanorama.lan"],
      "env": { "SCANORAMA_API_KEY_FILE": "/home/you/.config/scanorama/api-key" }
    }
  }
}
```

### Claude Code

```bash
# Read-only inventory access
claude mcp add scanorama --env SCANORAMA_API_KEY_FILE="$HOME/.config/scanorama/api-key" \
  -- scanorama mcp --server https://scanorama.lan

# Include host classification/annotation tools (each change still asks for confirmation)
claude mcp add scanorama-rw --env SCANORAMA_API_KEY_FILE="$HOME/.config/scanorama/api-key" \
  -- scanorama mcp --server https://scanorama.lan --allow-writes
```
