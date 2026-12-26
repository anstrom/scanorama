import { describe, it, expect } from "vitest";
import { identitySourceLabel } from "./identity-sources";
import type { components } from "../api/types";

type Source = NonNullable<components["schemas"]["handlers.HostResponse"]["display_name_source"]>;

describe("identitySourceLabel", () => {
  // Record makes the type check fail when the API gains a source without a label here.
  const labels: Record<Source, string> = {
    custom: "Custom",
    manual: "Manual",
    mdns: "mDNS",
    snmp: "SNMP",
    dns_zone: "DNS Zone",
    ptr: "PTR",
    cert: "Cert",
    hostname: "Hostname",
    ip: "IP",
  };

  it.each(Object.entries(labels))("labels %s as %s", (source, label) => {
    expect(identitySourceLabel(source)).toBe(label);
  });

  it.each(["other", "constructor", "__proto__"])("shows a source it does not know as it is: %s", (source) => {
    expect(identitySourceLabel(source)).toBe(source);
  });
});
