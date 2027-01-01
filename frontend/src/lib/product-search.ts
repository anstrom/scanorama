interface SearchProduct {
  id: string;
  name: string;
  aliases?: string[];
  vendor?: string;
  family?: string;
  model?: string;
  models?: string[];
  model_codes?: string[];
}

export function normalize(value: string) {
  return value.normalize("NFKD").replace(/\p{M}/gu, "").toLowerCase().replace(/[^\p{L}\p{N}]/gu, "");
}

/**
 * Codes are compared as written: without punctuation, the code iPhone7,1 of the
 * iPhone 6 Plus would match a search for iPhone 7.
 */
const minCodePrefix = 2;

/** Keep the caller's sort within each group. Limit results only after ranking. */
export function searchProducts<T extends SearchProduct>(
  products: readonly T[],
  query: string,
  extraMatch?: (product: T) => boolean,
): T[] {
  if (!query.trim()) return [...products];
  const term = normalize(query);
  if (!term) return [];

  const code = query.trim().toLowerCase();
  const words = code.split(/\s+/).filter(normalize);
  const exact: T[] = [];
  const prefix: T[] = [];
  const partial: T[] = [];
  for (const product of products) {
    const names = [product.id, product.name, ...(product.aliases ?? [])].map(normalize);
    const codes = (product.model_codes ?? []).map((value) => value.toLowerCase());
    if (names.includes(term) || codes.includes(code)) {
      exact.push(product);
      continue;
    }
    const other = [product.vendor, product.family, product.model, ...(product.models ?? [])];
    const fields = [...names, ...other.map((value) => normalize(value ?? ""))];
    if (fields.some((field) => field.startsWith(term))) {
      prefix.push(product);
    } else if (
      fields.some((field) => field.includes(term)) ||
      words.every((word) => codes.includes(word) || fields.some((field) => field.includes(normalize(word)))) ||
      (code.length >= minCodePrefix && codes.some((value) => value.startsWith(code))) ||
      extraMatch?.(product)
    ) {
      partial.push(product);
    }
  }
  return [...exact, ...prefix, ...partial];
}
