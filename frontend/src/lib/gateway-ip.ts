// Loose shape check for an IPv4 or IPv6 address; the server validates it.
const IP_ADDRESS_PATTERN = /^[\da-fA-F:.]+$/;

/**
 * Returns an error message for a gateway IP typed into a network form, or
 * null when it is acceptable. An empty value means "no gateway".
 */
export function gatewayIPError(value: string): string | null {
  const trimmed = value.trim();
  if (!trimmed) return null;
  if (!IP_ADDRESS_PATTERN.test(trimmed) || !/[.:]/.test(trimmed)) {
    return "Gateway IP must be an IP address (e.g. 192.168.1.1), not a range or hostname.";
  }
  return null;
}
