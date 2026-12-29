import fixtures from "../../../test/fixtures/identity/decisions.json";
import type { Identity } from "../routes/hosts/identity";

export function identityCase(name: string, index = 0): Identity {
  const check = fixtures.cases.find((item) => item.name === name)?.checks[index];
  if (!check) throw new Error(`Missing identity fixture ${name}[${index}]`);
  return check.identity as Identity;
}
