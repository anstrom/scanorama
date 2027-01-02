import { useState } from "react";
import { ArrowDown, ArrowUp, Save } from "lucide-react";
import { useUpdateSetting } from "../../api/hooks/use-dashboard";
import { Button } from "../../components/button";
import { useToast } from "../../components/toast-provider";
import {
  DEFAULT_RANK_ORDER,
  IDENTITY_RANK_KEY,
  identitySourceLabel,
  parseRankOrder,
} from "../../lib/identity-sources";

const SOURCE_HINTS: Record<string, string> = {
  cert: "TLS certificate name that DNS resolves to the host",
  mdns: "Name the host announces on the local network",
  snmp: "System name reported over SNMP",
  dns_zone: "Record in a synced DNS zone",
  ptr: "Reverse DNS record of the address",
};

const sameOrder = (a: readonly string[], b: readonly string[]) => a.join() === b.join();

/** Edits identity.rank_order by moving the sources up and down. */
export function NameSourceOrder({ value, readOnly }: { value: string; readOnly: boolean }) {
  const { toast } = useToast();
  const { mutateAsync: updateSetting, isPending } = useUpdateSetting();
  const saved = parseRankOrder(value);
  const [order, setOrder] = useState(saved);

  // Start over from the saved order when it changes, here or elsewhere.
  const [prevValue, setPrevValue] = useState(value);
  if (prevValue !== value) {
    setPrevValue(value);
    setOrder(saved);
  }
  const dirty = !sameOrder(order, saved);

  function move(index: number, by: 1 | -1) {
    const next = [...order];
    [next[index], next[index + by]] = [next[index + by]!, next[index]!];
    setOrder(next);
  }

  async function handleSave() {
    try {
      await updateSetting({ key: IDENTITY_RANK_KEY, value: JSON.stringify(order) });
      toast.success("Setting saved.");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to save setting.");
    }
  }

  return (
    <div className="py-2.5" data-unsaved-draft={dirty || undefined}>
      <p id="name-source-order" className="text-xs font-medium text-text-primary mb-0.5">
        Name source order
      </p>
      <p className="text-[11px] text-text-muted mb-2">
        A host is shown by the first of these sources that has a usable name for it. Custom names and
        hostnames you typed always come first.
      </p>
      <ol
        aria-labelledby="name-source-order"
        className="rounded border border-border divide-y divide-border/40"
      >
        {order.map((source, i) => {
          const label = identitySourceLabel(source);
          return (
            <li key={source} className="flex items-center gap-3 px-3 py-1.5">
              <span className="text-xs text-text-muted tabular-nums w-4">{i + 1}</span>
              <div className="flex-1 min-w-0">
                <span className="text-xs text-text-primary">{label}</span>
                <p className="text-[11px] text-text-muted">{SOURCE_HINTS[source]}</p>
              </div>
              {!readOnly && (
                <div className="flex gap-1 shrink-0">
                  <Button
                    size="sm"
                    variant="ghost"
                    className="disabled:opacity-40"
                    aria-label={`Move ${label} up`}
                    icon={<ArrowUp className="h-3 w-3" />}
                    disabled={i === 0 || isPending}
                    onClick={() => move(i, -1)}
                  />
                  <Button
                    size="sm"
                    variant="ghost"
                    className="disabled:opacity-40"
                    aria-label={`Move ${label} down`}
                    icon={<ArrowDown className="h-3 w-3" />}
                    disabled={i === order.length - 1 || isPending}
                    onClick={() => move(i, 1)}
                  />
                </div>
              )}
            </li>
          );
        })}
      </ol>
      {!readOnly && (
        <div className="flex justify-end gap-2 mt-2">
          <Button
            variant="ghost"
            className="text-xs h-7 px-2 disabled:opacity-40"
            disabled={sameOrder(order, DEFAULT_RANK_ORDER) || isPending}
            onClick={() => setOrder([...DEFAULT_RANK_ORDER])}
          >
            Use default order
          </Button>
          <Button
            className="text-xs h-7 px-2"
            icon={<Save className="h-3 w-3" />}
            loading={isPending}
            disabled={!dirty}
            onClick={() => void handleSave()}
          >
            Save
          </Button>
        </div>
      )}
    </div>
  );
}
