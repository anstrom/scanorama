/** Round values up to max, at most three of them, for the gridlines. */
export function gridValues(max: number): number[] {
  let step = 1;
  for (let i = 0; max / step > 3; i++) step *= i % 3 === 1 ? 2.5 : 2;
  return Array.from({ length: Math.floor(max / step) }, (_, i) => (i + 1) * step);
}
