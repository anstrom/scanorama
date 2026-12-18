// The attention signals a service group can carry, and what each one means.

import type { ServiceSignal } from "../../api/hooks/use-services";

export interface SignalMeta {
  id: ServiceSignal;
  label: string;
  description: string;
  tone: string;
}

export const SIGNALS: SignalMeta[] = [
  {
    id: "cleartext",
    label: "Cleartext access",
    description:
      "Remote access or file transfer without encryption: telnet, ftp, tftp, rlogin, rsh, rexec and VNC.",
    tone: "bg-danger/15 text-danger",
  },
  {
    id: "database",
    label: "Databases",
    description:
      "Services on ports the Port Database files under databases, reachable over the network.",
    tone: "bg-purple-100 text-purple-700 dark:bg-purple-900/30 dark:text-purple-300",
  },
  {
    id: "single_host",
    label: "Single host",
    description:
      "Service names that run on exactly one host: outliers worth a look.",
    tone: "bg-warning/15 text-warning",
  },
  {
    id: "new",
    label: "New in 7 days",
    description:
      "First seen open in the last 7 days on a host that had been scanned before. " +
      "Ports that a wider scan profile covers for the first time count too.",
    tone: "bg-accent/15 text-accent",
  },
  {
    id: "version_spread",
    label: "Version spread",
    description: "Products that run in three or more versions.",
    tone: "bg-text-muted/15 text-text-secondary",
  },
];

export const SIGNAL_BY_ID = new Map<string, SignalMeta>(
  SIGNALS.map((s) => [s.id, s]),
);
