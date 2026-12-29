interface SearchProduct {
  id: string;
  name: string;
  aliases?: string[];
  vendor?: string;
  family?: string;
  model?: string;
  models?: string[];
}

function normalize(value: string) {
  return value.normalize("NFKD").replace(/\p{M}/gu, "").toLowerCase().replace(/[^\p{L}\p{N}]/gu, "");
}

/** Keep the caller's sort within each group. Limit results only after ranking. */
export function searchProducts<T extends SearchProduct>(
  products: readonly T[],
  query: string,
  extraMatch?: (product: T) => boolean,
): T[] {
  if (!query.trim()) return [...products];
  const term = normalize(query);
  if (!term) return [];

  const words = query.split(/\s+/).map(normalize).filter(Boolean);
  const exact: T[] = [];
  const prefix: T[] = [];
  const partial: T[] = [];
  for (const product of products) {
    const names = [product.id, product.name, ...(product.aliases ?? [])].map(normalize);
    if (names.includes(term)) {
      exact.push(product);
      continue;
    }
    const other = [product.vendor, product.family, product.model, ...(product.models ?? [])];
    const fields = [...names, ...other.map((value) => normalize(value ?? ""))];
    if (fields.some((field) => field.startsWith(term))) {
      prefix.push(product);
    } else if (
      fields.some((field) => field.includes(term)) ||
      words.every((word) => fields.some((field) => field.includes(word))) ||
      extraMatch?.(product)
    ) {
      partial.push(product);
    }
  }
  return [...exact, ...prefix, ...partial];
}
