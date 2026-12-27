/** "3 hosts", "1 host". */
export function hostCount(n: number): string {
  return `${n} host${n === 1 ? "" : "s"}`;
}
