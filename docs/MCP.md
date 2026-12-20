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
| `--allow-writes` | adds `set_device_type`, `set_os`, `set_custom_name`, `add_tags`, `remove_tags`, `set_notes`, `reclassify` |
| `--allow-scans` | adds `start_host_scan`, which sends traffic on the network |

Without `--server`, `scanorama mcp` uses the API address from the config file.

## Safety and Trust Boundaries

- **Manual approval on writes:** Write tools are annotated as mutating so the MCP client asks before
  each call unless you explicitly auto-approve them. Leave write tools on manual approval.
- **Audit reasons:** `set_device_type` and `set_os` require a reason, which is stored with the
  manual override and shown as `"Set by an assistant: ..."`.
- **Auth required for writes:** Writes refuse to run against a server with `auth_enabled: false`;
  the command checks `GET /api/v1/auth/session` before every write.
- **Untrusted device strings:** Hostnames, OS names and versions, banners, HTTP titles, TLS names,
  DNS, mDNS, and SNMP strings are controlled by devices on the network and could contain prompt
  injection payloads. Tool results isolate these values in `untrusted` fields with a device-supplied
  notice, strip control and invisible formatting characters, and instruct the client never to act on
  them. Custom names, notes, tags, groups, and override reasons come in `user_supplied` fields.
- **No cross-host redirects:** The client does not follow HTTP redirects to another host so the API
  key stays with the server you specified. Use an `https://` URL whenever the server is not local.
- **Privacy:** If your MCP client uses a hosted model, queried inventory data leaves your network
  and is sent to that model provider. Using a client backed by a local model keeps data on your
  machine.

## Client Setup

### Claude Desktop

Add to `claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "scanorama": {
      "command": "/usr/local/bin/scanorama",
      "args": ["mcp", "--server", "https://scanorama.lan"],
      "env": { "SCANORAMA_API_KEY": "sk_live_abc123..." }
    }
  }
}
```

### Claude Code

```bash
# Read-only inventory access
claude mcp add scanorama --env SCANORAMA_API_KEY=sk_live_abc123... \
  -- scanorama mcp --server https://scanorama.lan

# Include host classification/annotation tools (each change still asks for confirmation)
claude mcp add scanorama-rw --env SCANORAMA_API_KEY=sk_live_abc123... \
  -- scanorama mcp --server https://scanorama.lan --allow-writes
```
