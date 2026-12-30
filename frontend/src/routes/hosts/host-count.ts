export function addressCount(n: number): string {
  return `${n} address${n === 1 ? "" : "es"}`;
}

/** "3 hosts", "1 host". */
export function hostCount(n: number): string {
  return `${n} host${n === 1 ? "" : "s"}`;
}
