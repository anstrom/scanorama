# Assistant-Led Host Identification (MCP)

`scanorama mcp` exposes your inventory to an MCP client (such as Claude Desktop or Claude Code) over
stdio so an assistant can inspect the evidence Scanorama has collected for a host — names, open
ports, banners, HTTP titles, TLS certificate names, MAC vendor, OS guess and accuracy — and help
identify hosts that the built-in classifier could not.

Scanorama does not call any language model itself; the MCP client performs the reasoning. The
command talks to a running Scanorama server through the REST API using an API key, just like the
other CLI commands.

## Flags and Available Tools

| Flag | Tools |
|------|-------|
| *(none)* | `list_hosts`, `get_host`, `list_unidentified_hosts`, `search_services`, `get_network_summary` (read only) |
| *(authenticated reads)* | `list_private_rules`, `get_product_match`, `preview_private_rule`, `preview_product_contribution` |
| `--allow-catalog-writes` | adds `confirm_private_rule` when the client starts. The server also needs `api.allow_catalog_writes: true`. |
| `--allow-writes` | adds `set_device_type`, `set_os`, `set_custom_name`, `add_tags`, `remove_tags`, `set_notes`, `append_notes`, `reclassify` |
| `--allow-scans` | adds `start_host_scan`, which sends traffic on the network and refuses a host whose `ip_vacated` is true |

Hosts in the results of `list_hosts`, `get_host` and `list_unidentified_hosts`, and the `host` that a
write tool returns, have `ip_vacated`. It is `true` when another host has taken over the host's last
known address, so `ip_address` may belong to a different device now. `start_host_scan` refuses such a
host and says why: with a `profile_id`, that the address is only the last known one and nothing was
scanned; without one, the server's reason, that the address has been taken over by another host.

`list_unidentified_hosts` covers two groups: hosts of unknown type, and hosts of another type that
the classifier inferred with a confidence of at most `max_confidence` (default 50). A call returns
`limit` hosts (default 10, at most 25), shared between the groups while both have hosts left. A page
lists its unknown hosts first, then its low-confidence ones, each group newest discovered first.
`total_unknown` and `total_low_confidence` count the groups; pass `page` up to `total_pages` for the
rest. Identifying a host moves later ones to earlier pages, so read every page before changing hosts.

`get_network_summary` without a network also lists the configured networks. Disabled ones are
included, with `is_active: false`, and `total_networks` counts them all. It lists at most 1,000 and
sets `networks_truncated` when there are more.

With or without a network it counts hosts by OS family the same way: every family is listed, and hosts
without one count as `Unknown`. A summary of one network counts at most 1,000 hosts; beyond that
`truncated` is set, and `counted_hosts` says how many of `total_hosts` the lists cover.

Without `--server`, `scanorama mcp` uses `SCANORAMA_SERVER_URL`, or else the API address from the config file.
If the server's certificate comes from a private CA, set `SCANORAMA_CA_FILE` to the CA's PEM file in the client's
environment; see [TLS](DEPLOYMENT.md#tls).

## Remember a product on this installation

Use a manual device label for a single host. Use a private product rule when the same
evidence should identify other devices too. Private matches appear in `get_product_match`
and leave device-type labels unchanged. No GitHub account, checkout or submission is involved.
Private rules stay out of public exports, generated docs and contribution drafts.
Sharing a finding requires a separate opt-in and a sanitized contribution.

For a fully local workflow, run Scanorama, the MCP client and a local model on your machine.
A hosted model can receive rule text and other tool results even if you never publish them.
Keep the API key in the client's environment or use `SCANORAMA_API_KEY_FILE`.
All private tools, including previews, require `api.auth_enabled: true`. To allow saving,
also enable `allow_catalog_writes: true` in the server's `api` configuration, restart the server
and configure the MCP client to launch this command
(adjust the address to your local server).

```sh
scanorama mcp --server http://127.0.0.1:8080 --allow-catalog-writes
```

Omit the flag to keep previews read-only. Neither `--allow-writes` nor `--allow-scans` permits
catalog changes. Keep confirmation under manual approval in your client.

1. Use `list_private_rules` for the current revision. Pick a stable ID starting with `local-`.
2. Ask for a preview with action `upsert`, that revision, the intended host UUID in
   `target_host`, and a `rule` containing the ID and complete YAML. For example, if your
   confirmed studio players have a distinctive hostname prefix, try this definition.

   ```yaml
   schema_version: 1
   kind: product
   id: local-studio-player
   manufacturer: Example
   name: Studio player
   provenance: Confirmed local naming convention
   rules:
     - signal: hostname
       operator: prefix
       pattern: studio-player-
       strength: strong
   ```

   When stored evidence identifies a shared platform rather than a single product, use
   `kind: platform` instead (`manufacturer` is optional). A platform match never establishes
   a product on its own, and private products can reference it via `platforms:`:

   ```yaml
   schema_version: 1
   kind: platform
   id: local-shared-gateway
   name: Shared gateway platform
   provenance: Confirmed local gateway family
   rules:
     - signal: hostname
       operator: regex
       pattern: '^gateway-[0-9]{4}-[0-9]{4}-[0-9]{4}$'
       strength: moderate
   ```

   `tls_product` and `http_server` match only normalized tokens (`wiim-pro` and `linkplay`,
   plus `esp-idf` for `http_server`), not raw certificate names or `Server` headers. A private
   definition is rejected if any one of its `tls_product` or `http_server` conditions can match
   none of them, even when its other conditions could match. For other devices, use
   `hostname`, `http_title`, `os_text` or `service_banner`.

3. Inspect the before and after rules and target match. Check `unrelated_affected` and
   `manual_affected` (hosts whose device type a user set or confirmed) for unintended
   matches before approving. Narrow the pattern and
   preview again if needed. Counts reflect stored observations at preview time.
4. After approval, `confirm_private_rule` takes only the preview handle. Check its action
   and rule ID (or `rollback:catalog` or `disable-all:catalog`) against the preview. The handle expires in five
   minutes and works once for the same caller. If the revision changes or the
   handle expires, list the current rules and review a fresh preview.
5. Verify with `get_product_match`. To revise a rule, preview another upsert with the
   same ID. To pause or resume it, use `disable` or `enable` with `rule_id`. To restore
   the previous private rule set, use `rollback` without a rule. Each change requires
   preview and confirmation.

If an upgrade rejects a private rule, only that rule stops applying. The Products page and
`diagnostics` from `list_private_rules` name it and the reason. Revise it with `upsert`, or
`disable` it. In a preview, `diagnostics` entries with a `recovery` are
rules that would not apply after saving; the others are notices.
To suspend everything at once, preview `disable-all` without a rule or rule ID. This suspends
**every private rule**, including compatible ones, after confirmation. Review the full change
list first.
Stored YAML and override pins are preserved even for unsupported definitions.
Revise disabled entries with `upsert`, then preview and confirm `enable` one at
a time. Activation validates each definition against the current catalog.
An unreadable private file or a rejected administrator catalog blocks every private catalog
change, including a rollback: repair the file, restore a backup, or ask the administrator to
correct the administrator catalog.

See [catalog storage and recovery](../internal/products/README.md#local-catalog-storage)
for backups and conflicts with administrator rules.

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
