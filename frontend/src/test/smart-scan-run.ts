import type { ServicesSmartRunResponse, ServicesSmartRunStage } from "../api/generated";

const QUESTIONS = [
  ["port_expansion", "Which ports are open?"],
  ["service_scan", "What runs on them?"],
  ["identity_enrichment", "What is it called?"],
] as const;

/** Three stages as the API sends them, waiting unless overridden by position. */
export function smartStages(...overrides: Partial<ServicesSmartRunStage>[]): ServicesSmartRunStage[] {
  return QUESTIONS.map(([id, question], i) => ({
    id, question, state: "waiting", started_at: null, finished_at: null, duration_ms: null,
    reason: "", result: "", scan_ids: [], checks: [],
    tcp: { checked: 0, open: [], new: [] }, udp: { checked: 0, open: [], new: [] },
    ...overrides[i],
  }));
}

export const START = "2027-01-01T14:00:00Z";

export const portsDone: Partial<ServicesSmartRunStage> = {
  state: "done", started_at: START, duration_ms: 2097, change: "changed",
  result: "Found 2 open TCP ports. 10 UDP ports did not reply.",
  tcp: { checked: 76, open: [22, 9330], new: [9330] },
  udp: { checked: 12, open: [], new: [] },
  checks: [
    { id: "tcp", name: "TCP connection", description: "Tries a TCP connection.", outcome: "answered", result: "Found 2 open TCP ports." },
    { id: "udp", name: "UDP probe", description: "Sends UDP probes.", outcome: "no_reply", result: "No reply." },
  ],
};

export function smartRun(overrides: Partial<ServicesSmartRunResponse> = {}): ServicesSmartRunResponse {
  return {
    id: "run-1", host_id: "host-1", address: "192.0.2.20", state: "running", started_at: START, finished_at: null,
    reason: "You started this Smart Scan.", best_answer: "Server",
    stages: smartStages(portsDone, { state: "running", started_at: START, reason: "Port 9330/tcp is newly open.", result: "Asking 2 ports what runs on them. This can take a few minutes." }),
    changes: [], unchanged: [],
    ...overrides,
  };
}
