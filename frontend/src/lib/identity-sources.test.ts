import { describe, it, expect } from "vitest";
import { hostDisplayName, identitySourceLabel, parseRankOrder } from "./identity-sources";
import type { HandlersHostResponse } from "../api/generated";

type Source = NonNullable<HandlersHostResponse["display_name_source"]>;

describe("identitySourceLabel", () => {
  // Record makes the type check fail when the API gains a source without a label here.
  const labels: Record<Source, string> = {
    custom: "Custom",
    manual: "Manual",
    mdns: "mDNS",
    "cast.info": "Cast device information",
    "airplay.info": "AirPlay device information",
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

describe("hostDisplayName", () => {
  it("hides a repeated address even without a source", () => {
    expect(hostDisplayName({ display_name: "192.0.2.12", ip_address: "192.0.2.12" })).toBeUndefined();
  });

  it("is the display name", () => {
    expect(hostDisplayName({ display_name: "nas.example.test", display_name_source: "ptr" })).toBe("nas.example.test");
  });

  it("is undefined when the address stands in for a name", () => {
    expect(hostDisplayName({ display_name: "192.0.2.12", display_name_source: "ip" })).toBeUndefined();
  });

  it("is undefined without a display name", () => {
    expect(hostDisplayName({})).toBeUndefined();
    expect(hostDisplayName({ display_name: "" })).toBeUndefined();
  });
});

describe("parseRankOrder", () => {
  it.each([
    ['["ptr", "dns_zone", "snmp", "mdns", "cert"]', ["ptr", "dns_zone", "snmp", "mdns", "cert"]],
    ['["snmp","ptr"]', ["snmp", "ptr", "cert", "mdns", "dns_zone"]],
    ['["guess","ptr","manual","ptr"]', ["ptr", "cert", "mdns", "snmp", "dns_zone"]],
    ["[]", ["cert", "mdns", "snmp", "dns_zone", "ptr"]],
    ["null", ["cert", "mdns", "snmp", "dns_zone", "ptr"]],
    ["not json", ["cert", "mdns", "snmp", "dns_zone", "ptr"]],
  ])("reads %s as the server does", (value, want) => {
    expect(parseRankOrder(value)).toEqual(want);
  });
});
