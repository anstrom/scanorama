import { useState, useEffect, useRef, useMemo, useCallback } from "react";
import { ChevronDown, ChevronUp, Search } from "lucide-react";
import { WsManager } from "../lib/ws";
import type { WsStatus } from "../lib/ws";
import { useAuth } from "../lib/auth";
import { useLogs } from "../api/hooks/use-system";
import type { LogEntry, LogLevel } from "../api/hooks/use-system";
import { cn, formatRelativeTime, formatAbsoluteTime } from "../lib/utils";
import { Skeleton } from "./skeleton";

// ── Constants ──────────────────────────────────────────────────────────────────────────────

const MAX_WS_ENTRIES = 500;

const LOG_LEVELS = ["debug", "info", "warn", "error"] as const satisfies readonly LogLevel[];

// ── Helpers ────────────────────────────────────────────────────────────────────────────────

function levelBadgeClass(level: string): string {
  switch (level.toLowerCase()) {
    case "debug":
      return "text-text-muted bg-surface-raised";
    case "info":
      return "text-accent bg-accent/10";
    case "warn":
      return "text-warning bg-warning/10";
    case "error":
      return "text-danger bg-danger/10";
    default:
      return "text-text-muted bg-surface-raised";
  }
}

// Stable key per entry — combines timestamp + index so duplicates are safe
function entryRowKey(entry: LogEntry, idx: number): string {
  return `${entry.time}|${idx}|${entry.message.slice(0, 32)}`;
}

// ── Sub-components ─────────────────────────────────────────────────────────────────────────────

interface LogEntryRowProps {
  entry: LogEntry;
  rowKey: string;
  expanded: boolean;
  onToggle: (key: string) => void;
}

function LogEntryRow({ entry, rowKey, expanded, onToggle }: LogEntryRowProps) {
  const hasAttrs =
    entry.attrs !== undefined && Object.keys(entry.attrs).length > 0;

  return (
    <div className="px-3 py-2 border-b border-border last:border-0 hover:bg-surface-raised/40 transition-colors">
      {/* Main row */}
      <div className="flex items-start gap-2 flex-wrap min-w-0">
        {/* Level badge */}
        <span
          className={cn(
            "inline-flex items-center px-1.5 rounded text-[10px] font-semibold uppercase shrink-0 leading-5",
            levelBadgeClass(entry.level),
          )}
        >
          {entry.level.slice(0, 5)}
        </span>

        {/* Timestamp — absolute time on hover */}
        <span
          className="text-text-muted text-[11px] shrink-0 whitespace-nowrap leading-5 cursor-default"
          title={formatAbsoluteTime(entry.time)}
        >
          {formatRelativeTime(entry.time)}
        </span>

        {/* Component badge */}
        {entry.component !== undefined && entry.component !== "" && (
          <span className="inline-flex items-center px-1.5 rounded text-[10px] bg-surface-raised text-text-secondary shrink-0 leading-5">
            {entry.component}
          </span>
        )}

        {/* Message */}
        <span className="text-text-primary flex-1 min-w-0 wrap-break-word leading-5 text-[11px]">
          {entry.message}
        </span>

        {/* Expand / collapse attrs */}
        {hasAttrs && (
          <button
            onClick={() => onToggle(rowKey)}
            className="shrink-0 text-text-muted hover:text-text-secondary transition-colors leading-5 mt-0.5"
            title={expanded ? "Hide attributes" : "Show attributes"}
          >
            {expanded ? (
              <ChevronUp className="h-3 w-3" />
            ) : (
              <ChevronDown className="h-3 w-3" />
            )}
          </button>
        )}
      </div>

      {/* Expanded attrs */}
      {expanded && entry.attrs !== undefined && (
        <div className="mt-1.5 ml-1 pl-3 border-l-2 border-border space-y-0.5">
          {Object.entries(entry.attrs).map(([k, v]) => (
            <div key={k} className="text-[10px]">
              <span className="text-text-muted">{k}:</span>{" "}
              <span className="text-text-secondary">{v}</span>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

// ── Main component ─────────────────────────────────────────────────────────────────────────────

/** Fills the height of a flex column; its entries scroll inside it. */
export function LogViewer() {
  const [selectedLevels, setSelectedLevels] = useState<Set<LogLevel>>(new Set());
  const [searchInput, setSearchInput] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [wsEntries, setWsEntries] = useState<LogEntry[]>([]);
  const [autoScroll, setAutoScroll] = useState(true);
  const [expandedKeys, setExpandedKeys] = useState<Set<string>>(new Set());
  const listRef = useRef<HTMLDivElement>(null);

  const { signedIn, authRequired } = useAuth();
  const [manager, setManager] = useState<WsManager | null>(null);
  const [status, setStatus] = useState<WsStatus>("disconnected");

  // Dedicated WS connection to the logs endpoint
  useEffect(() => {
    if (authRequired) return;
    const wsProtocol = window.location.protocol === "https:" ? "wss:" : "ws:";
    const url = `${wsProtocol}//${window.location.host}/api/v1/ws/logs`;
    const mgr = new WsManager(url);
    const unsub = mgr.onStatusChange((s) => {
      setStatus(s);
    });
    const timerId = setTimeout(() => {
      mgr.connect();
      setManager(mgr);
    }, 0);
    return () => {
      clearTimeout(timerId);
      unsub();
      mgr.disconnect();
      setManager(null);
      setStatus("disconnected");
    };
  }, [signedIn, authRequired]);

  // ── Debounce search ──────────────────────────────────────────────────────────────────────────────

  useEffect(() => {
    const timer = setTimeout(() => setDebouncedSearch(searchInput), 300);
    return () => clearTimeout(timer);
  }, [searchInput]);

  // ── Level filter handlers ─────────────────────────────────────────────────────────────────────────────

  const toggleLevel = useCallback((level: LogLevel) => {
    setSelectedLevels((prev) => {
      const next = new Set(prev);
      if (next.has(level)) next.delete(level);
      else next.add(level);
      return next;
    });
  }, []);

  const clearLevels = useCallback(() => {
    setSelectedLevels(new Set());
  }, []);

  // ── REST query ────────────────────────────────────────────────────────────────────────────────

  // The live connection's entries are filtered here; without them the server
  // filters, as each response holds only one page of its entries.
  const isLive = status === "connected";
  const showLiveEntries = isLive && wsEntries.length > 0;

  const {
    data: restData,
    isLoading,
    isError,
    hasNextPage,
    fetchNextPage,
    isFetchNextPageError,
    fetchStatus,
    refetch,
  } = useLogs(
    {
      levels:
        selectedLevels.size > 0
          ? LOG_LEVELS.filter((level) => selectedLevels.has(level))
          : undefined,
      search: debouncedSearch || undefined,
    },
    { enabled: !showLiveEntries },
  );

  // ── WS subscriptions ─────────────────────────────────────────────────────────────────────────────
  //
  // Subscribes to log_history (history burst on connect) and log_entry (stream).
  // Note: the backend serves these on /api/v1/ws/logs. They will appear here if
  // the general /api/v1/ws endpoint also relays them, or when the WsProvider URL
  // is pointed at /api/v1/ws/logs.

  useEffect(() => {
    if (manager === null) return;

    const unsubHistory = manager.on("log_history", (msg) => {
      const payload = msg.data as { entries: LogEntry[]; total: number };
      if (Array.isArray(payload?.entries)) {
        setWsEntries(payload.entries.slice(-MAX_WS_ENTRIES));
      }
    });

    const unsubEntry = manager.on("log_entry", (msg) => {
      const entry = msg.data as LogEntry;
      setWsEntries((prev) => {
        const next = [...prev, entry];
        return next.length > MAX_WS_ENTRIES
          ? next.slice(-MAX_WS_ENTRIES)
          : next;
      });
    });

    return () => {
      unsubHistory();
      unsubEntry();
    };
  }, [manager]);

  // ── Auto-scroll ────────────────────────────────────────────────────────────────────────────────

  useEffect(() => {
    if (autoScroll && listRef.current) {
      listRef.current.scrollTop = listRef.current.scrollHeight;
    }
  }, [wsEntries, autoScroll]);

  // ── Displayed entries ──────────────────────────────────────────────────────────────────────────────

  const displayEntries = useMemo<LogEntry[]>(() => {
    if (showLiveEntries) {
      return wsEntries.filter((entry) => {
        if (
          selectedLevels.size > 0 &&
          !selectedLevels.has(entry.level.toLowerCase() as LogLevel)
        ) {
          return false;
        }
        if (
          debouncedSearch !== "" &&
          !entry.message.toLowerCase().includes(debouncedSearch.toLowerCase())
        ) {
          return false;
        }
        return true;
      });
    }
    return restData?.pages.flatMap((page) => page.data) ?? [];
  }, [showLiveEntries, wsEntries, restData, selectedLevels, debouncedSearch]);

  // Offline, a request waits as "paused", which the isFetching flags leave out.
  const isRequesting = fetchStatus !== "idle";
  // Also when a refetch failed and an earlier response is still shown. A failure
  // to load more is reported beside its button instead.
  const loadFailed = !showLiveEntries && isError && !isFetchNextPageError;
  // Not after a failed refetch: loading another page would succeed or fail on its
  // own and take the warning with it, leaving old entries to look current.
  const hasMore = !isLive && hasNextPage && !loadFailed;

  // ── Expand/collapse attrs ─────────────────────────────────────────────────────────────────────────────

  const toggleExpand = useCallback((key: string) => {
    setExpandedKeys((prev) => {
      const next = new Set(prev);
      if (next.has(key)) {
        next.delete(key);
      } else {
        next.add(key);
      }
      return next;
    });
  }, []);

  // ── Render ────────────────────────────────────────────────────────────────────────────────────

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3">
      {/* Toolbar */}
      <div className="flex flex-wrap items-center gap-2">
        {/* Level filter pills */}
        <div className="flex items-center gap-1">
          {/* All pill */}
          <button
            onClick={clearLevels}
            className={cn(
              "px-2 py-0.5 text-xs rounded transition-colors",
              selectedLevels.size === 0
                ? "bg-accent/20 text-accent font-medium"
                : "text-text-secondary hover:text-text-primary hover:bg-surface-raised",
            )}
          >
            All
          </button>

          {/* Individual level pills */}
          {LOG_LEVELS.map((level) => (
            <button
              key={level}
              onClick={() => toggleLevel(level)}
              className={cn(
                "px-2 py-0.5 text-xs rounded transition-colors",
                selectedLevels.has(level)
                  ? "bg-accent/20 text-accent font-medium"
                  : "text-text-secondary hover:text-text-primary hover:bg-surface-raised",
              )}
            >
              {level.charAt(0).toUpperCase() + level.slice(1)}
            </button>
          ))}
        </div>

        {/* Search */}
        <div className="relative flex-1 min-w-35">
          <Search className="absolute left-2 top-1/2 -translate-y-1/2 h-3 w-3 text-text-muted pointer-events-none" />
          <input
            type="text"
            placeholder="Search messages…"
            value={searchInput}
            onChange={(e) => setSearchInput(e.target.value)}
            className={cn(
              "w-full pl-6 pr-2 py-0.5 text-xs rounded border",
              "bg-surface-raised border-border text-text-primary",
              "placeholder:text-text-muted",
              "focus:outline-none focus:border-accent/50",
            )}
          />
        </div>

        {/* Live / Polling indicator */}
        <div className="flex items-center gap-1.5 text-xs shrink-0">
          <span
            className={cn(
              "w-1.5 h-1.5 rounded-full shrink-0",
              isLive ? "bg-success animate-pulse" : "bg-text-muted",
            )}
          />
          <span className={cn("text-text-muted", isLive && "text-success")}>
            {isLive ? "Live" : "Polling"}
          </span>
        </div>

        {/* Auto-scroll */}
        <label className="flex items-center gap-1.5 text-xs text-text-muted cursor-pointer select-none shrink-0">
          <input
            type="checkbox"
            checked={autoScroll}
            onChange={(e) => setAutoScroll(e.target.checked)}
            className="w-3 h-3 accent-accent"
          />
          Auto-scroll
        </label>
      </div>

      {loadFailed && (
        <div className="flex items-center gap-2 text-xs">
          <p role="alert" className="text-danger">
            {restData === undefined
              ? "Failed to load log entries."
              : "Failed to load log entries. What is shown may be out of date."}
          </p>
          <button
            type="button"
            onClick={() => void refetch()}
            disabled={isRequesting}
            className={cn(
              "px-2 py-0.5 rounded border border-border shrink-0",
              "text-text-secondary hover:text-text-primary hover:bg-surface-raised",
              "transition-colors disabled:opacity-50",
            )}
          >
            Retry
          </button>
        </div>
      )}

      {/* Log entries list */}
      <div
        ref={listRef}
        className="min-h-0 flex-1 overflow-y-auto rounded border border-border bg-background font-mono text-xs"
      >
        {/* Loading skeleton */}
        {isLoading && !isLive && (
          <div className="p-3 space-y-2">
            {Array.from({ length: 6 }).map((_, i) => (
              <div key={i} className="flex items-center gap-2">
                <Skeleton className="h-4 w-10 shrink-0" />
                <Skeleton className="h-4 w-16 shrink-0" />
                <Skeleton className="h-4 flex-1" />
              </div>
            ))}
          </div>
        )}

        {/* Empty state */}
        {!isLoading && !loadFailed && displayEntries.length === 0 && (
          <div className="flex items-center justify-center py-12 text-text-muted text-xs font-sans">
            No log entries found
          </div>
        )}

        {/* Entry rows */}
        {(!isLoading || isLive) &&
          displayEntries.map((entry, idx) => {
            const key = entryRowKey(entry, idx);
            return (
              <LogEntryRow
                key={key}
                entry={entry}
                rowKey={key}
                expanded={expandedKeys.has(key)}
                onToggle={toggleExpand}
              />
            );
          })}
      </div>

      {/* Load more */}
      {hasMore && (
        <div className="flex items-center justify-center gap-2 pt-1">
          <button
            // Loading more would cancel an unfinished refetch, and with it the
            // warning that refetch may end in.
            onClick={() => void fetchNextPage({ cancelRefetch: false })}
            disabled={isRequesting}
            className={cn(
              "px-3 py-1 text-xs rounded border border-border",
              "text-text-secondary hover:text-text-primary hover:bg-surface-raised",
              "transition-colors",
            )}
          >
            Load more
            {restData !== undefined && (
              <span className="ml-1.5 text-text-muted">
                ({restData.pages.length} / {restData.pages.at(-1)?.pagination.total_pages})
              </span>
            )}
          </button>
          {isFetchNextPageError && (
            <span role="alert" className="text-xs text-danger">
              Failed to load more entries.
            </span>
          )}
        </div>
      )}
    </div>
  );
}
