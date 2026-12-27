/** A display label for a catalog product, with its host-specific model when set. */
export function productLabel({
  name,
  manufacturer,
  model,
}: {
  name: string;
  manufacturer?: string;
  model?: string;
}): string {
  const product = name.trim();
  const vendor = manufacturer?.trim();
  const variant = model?.trim();
  let label = product;
  if (variant && !containsPart(product, variant)) {
    label = !product || containsPart(variant, product) ? variant : `${product} ${variant}`;
  }
  return vendor && !containsPart(label, vendor) ? [vendor, label].filter(Boolean).join(" ") : label;
}

function containsPart(label: string, part: string): boolean {
  const normalize = (text: string) =>
    ` ${text.toLowerCase().replace(/[\s()[\]{},:]+/g, " ").trim()} `;
  return normalize(label).includes(normalize(part));
}
