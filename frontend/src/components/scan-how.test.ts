// @vitest-environment node
import { describe, it, expect } from "vitest";
import {
  customSummary,
  hasManyPorts,
  isIPOrCIDR,
  profileSettings,
  profileSummary,
  smartBatchMessage,
  smartBlocker,
  smartScopeFor,
  type ProfileChoice,
} from "./scan-how";

const quick = {
  id: "quick",
  name: "Quick scan",
  scan_type: "syn" as const,
  ports: "22,80,443",
  timing: { template: "aggressive" as const },
  os_detection: true,
};

function choice(c: Partial<ProfileChoice> = {}): ProfileChoice {
  return { profile: quick, scanMode: "", portsOverride: "", osOverride: null, ...c };
}

describe("profileSummary", () => {
  it("describes the profile's own settings", () => {
    expect(profileSummary(choice())).toBe(
      'SYN stealth · ports from "Quick scan" (22,80,443) · timing T4 · OS detection',
    );
  });

  it("reflects overrides", () => {
    expect(
      profileSummary(choice({ scanMode: "udp", portsOverride: "53", osOverride: false })),
    ).toBe("UDP · ports 53 · timing T4");
  });

  it("abbreviates long port lists", () => {
    const long = Array.from({ length: 30 }, (_, i) => String(1000 + i)).join(",");
    expect(profileSummary(choice({ portsOverride: long }))).toContain("…");
  });

  it("is empty without a profile", () => {
    expect(profileSummary(choice({ profile: null }))).toBe("");
  });
});

describe("profileSettings", () => {
  it("sends only the profile when nothing is overridden", () => {
    expect(profileSettings(choice())).toEqual({ profile_id: "quick" });
  });

  it("omits an OS detection choice that matches the profile", () => {
    expect(profileSettings(choice({ osOverride: true }))).toEqual({ profile_id: "quick" });
  });

  it("sends overrides", () => {
    expect(
      profileSettings(choice({ scanMode: "connect", portsOverride: " 8080 ", osOverride: false })),
    ).toEqual({ profile_id: "quick", scan_type: "connect", ports: "8080", os_detection: false });
  });
});

describe("customSummary", () => {
  it("prompts for ports when empty", () => {
    expect(customSummary("connect", "", false)).toBe("TCP connect · no ports yet");
    expect(customSummary("syn", "80", true)).toBe("SYN stealth · ports 80 · OS detection");
  });
});

describe("smartScopeFor", () => {
  it("accepts one IP or CIDR", () => {
    expect(smartScopeFor(["10.0.0.0/24"])).toEqual({ cidr: "10.0.0.0/24" });
    expect(smartScopeFor(["10.0.0.5"])).toEqual({ cidr: "10.0.0.5" });
    expect(smartScopeFor(["fd00::/64"])).toEqual({ cidr: "fd00::/64" });
  });

  it("rejects none, several, or a hostname", () => {
    expect(smartScopeFor([])).toHaveProperty("problem");
    expect(smartScopeFor(["10.0.0.1", "10.0.0.2"])).toHaveProperty("problem");
    expect(smartScopeFor(["nas.local"])).toHaveProperty("problem");
  });

  it("isIPOrCIDR tells IPs from hostnames", () => {
    expect(isIPOrCIDR("192.168.1.1")).toBe(true);
    expect(isIPOrCIDR("printer")).toBe(false);
  });
});

describe("smartBlocker", () => {
  const summary = {
    no_os_info: { count: 1 },
    no_ports: { count: 0 },
    no_services: { count: 0 },
    stale: { count: 0 },
    total_hosts: 2,
  };
  it("is null when hosts can be queued", () => {
    expect(smartBlocker({ cidr: "10.0.0.0/24" }, summary)).toBeNull();
  });
  it("explains each blocked case", () => {
    expect(smartBlocker({ problem: "x" }, summary)).toBe("x");
    expect(smartBlocker({ cidr: "10.0.0.0/24" }, undefined)).toMatch(/Loading/);
    expect(smartBlocker({ cidr: "10.0.0.0/24" }, { ...summary, total_hosts: 0 })).toMatch(
      /run discovery/,
    );
    expect(
      smartBlocker({ cidr: "10.0.0.0/24" }, { ...summary, no_os_info: { count: 0 } }),
    ).toMatch(/well covered/);
  });
});

describe("smartBatchMessage", () => {
  it("says what was queued", () => {
    expect(smartBatchMessage({ queued: 1, skipped: 0, excluded: 0, details: [] })).toBe(
      "Smart scan queued for 1 host.",
    );
    expect(smartBatchMessage({ queued: 0, skipped: 2, excluded: 0, details: [] })).toBe(
      "No hosts needed scanning.",
    );
  });

  it("adds the excluded hosts it skipped", () => {
    expect(smartBatchMessage({ queued: 0, skipped: 3, excluded: 3, details: [] })).toBe(
      "Skipped 3 excluded hosts.",
    );
  });

  it("says which hosts were not up and which could not be queued", () => {
    expect(smartBatchMessage({ queued: 0, skipped: 2, unavailable: 2, details: [] })).toBe(
      "Skipped 2 hosts not up or ignored by scanning.",
    );
    expect(smartBatchMessage({ queued: 0, skipped: 1, failed: 1, details: [] })).toBe(
      "Could not queue a scan for 1 host.",
    );
  });

  it("names the hosts whose address another host holds", () => {
    expect(
      smartBatchMessage({ queued: 0, skipped: 1, excluded: 0, vacated: 1, details: [] }),
    ).toBe("Skipped 1 host whose address was taken over by another host.");
    expect(
      smartBatchMessage({ queued: 1, skipped: 3, excluded: 1, vacated: 2, details: [] }),
    ).toBe(
      "Smart scan queued for 1 host. Skipped 1 excluded host. " +
        "Skipped 2 hosts whose address was taken over by another host.",
    );
  });

  it("says which hosts already have a scan queued or running", () => {
    expect(
      smartBatchMessage({ queued: 0, skipped: 3, excluded: 0, in_flight: 3, details: [] }),
    ).toBe("3 hosts already have a scan queued or running.");
    expect(
      smartBatchMessage({ queued: 2, skipped: 2, excluded: 1, in_flight: 1, details: [] }),
    ).toBe(
      "Smart scan queued for 2 hosts. 1 host already has a scan queued or running. " +
        "Skipped 1 excluded host.",
    );
  });
});

describe("hasManyPorts", () => {
  it.each([
    ["1-999,998-999", false],
    ["1-999,443,1000", true],
    ["T:1-500,U:1-500", true],
    ["T:1-500,U:1-499,499", false],
    ["1-65535", true],
    ["", false],
    ["1-65536", false],
  ] as const)("counts distinct ports for %s", (ports, expected) => {
    expect(hasManyPorts(ports)).toBe(expected);
  });

  it("counts unprefixed ports once per enabled protocol", () => {
    expect(hasManyPorts("1-500", true)).toBe(true);
    expect(hasManyPorts("1-500")).toBe(false);
  });

  it("counts a stored list with an empty entry, which the server drops", () => {
    expect(hasManyPorts("22,,1-5000")).toBe(true);
    expect(hasManyPorts("22,,80")).toBe(false);
  });
});
