// Client-side copy of the server's setting rules
// (internal/api/handlers/settings_validation.go), so a bad value is reported
// before saving. The server stays the authority.
import { DISCOVERY_METHODS } from "../../lib/discovery-methods";

interface Bounds {
  min: number;
  max?: number;
}

const INT_BOUNDS: Record<string, Bounds> = {
  "scan.default_timing": { min: 0, max: 5 },
  "scan.max_concurrent": { min: 1 },
  "discovery.ping_timeout_ms": { min: 1 },
  "smartscan.full_tcp_cooldown_days": { min: 0, max: 3650 },
};

/** The range of an integer setting; counts and limits start at 0. */
export function intBounds(key: string): Bounds {
  return INT_BOUNDS[key] ?? { min: 0 };
}

const methods: string[] = DISCOVERY_METHODS.map((m) => m.value);
// The API also takes the alias tcp_connect for tcp.
const acceptedMethods = new Set([...methods, "tcp_connect"]);

function isMethodList(text: string): boolean {
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    return false;
  }
  return (
    Array.isArray(parsed) &&
    parsed.length > 0 &&
    parsed.every((m) => typeof m === "string" && acceptedMethods.has(m))
  );
}

/** Returns why value can't be saved for the setting, or null if it can. */
export function settingError(
  key: string,
  type: string,
  value: string,
): string | null {
  if (type === "int") {
    const { min, max } = intBounds(key);
    const text = value.trim();
    const n = Number(text);
    const whole = /^\d+$/.test(text) && Number.isSafeInteger(n);
    if (whole && n >= min && (max === undefined || n <= max)) return null;
    const range =
      max === undefined ? `of at least ${min}` : `from ${min} to ${max}`;
    return `Enter a whole number ${range}.`;
  }
  if (key === "discovery.methods" && !isMethodList(value)) {
    return `Enter a non-empty list of: ${methods.join(", ")}`;
  }
  return null;
}
