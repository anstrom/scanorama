import type { LocalRule } from "../../api/hooks/use-local-rules";

export function ruleText(rule: LocalRule) {
  return rule.model_table ? JSON.stringify({ model_table: rule.model_table }, null, 2) : rule.yaml ?? "";
}

export function parseRuleDraft(rule: LocalRule): LocalRule {
  const text = rule.yaml?.trimStart() ?? "";
  if (!/^\{\s*"(?:id|model_table)"\s*:/.test(text)) return rule;
  const decoded: LocalRule = JSON.parse(text);
  if (!Object.hasOwn(decoded, "model_table")) return rule;
  return { ...decoded, id: rule.id, override: rule.override };
}
