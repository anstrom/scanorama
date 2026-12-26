import {
  AreaChart,
  Area,
  XAxis,
  YAxis,
  Tooltip,
  ResponsiveContainer,
} from "recharts";
import { useNetworkDiscoveryJobs } from "../../api/hooks/use-networks";
import { Skeleton } from "../../components";
import { formatRelativeTime } from "../../lib/utils";

// ── Host count sparkline ──────────────────────────────────────────────────────

interface HostCountChartProps {
  networkId: string;
}

export function HostCountChart({ networkId }: HostCountChartProps) {
  const { data, isLoading, isError } = useNetworkDiscoveryJobs(networkId, {
    page_size: 20,
  });
  const jobs = (data?.data ?? [])
    .filter((j) => j.status === "completed" && j.hosts_found != null)
    .slice()
    .reverse(); // oldest first for the chart

  if (isLoading) {
    return <Skeleton className="h-20 w-full rounded" />;
  }

  if (isError && !data) {
    return <p className="text-xs text-danger">Failed to load discovery history.</p>;
  }

  if (jobs.length < 2) {
    return (
      <p className="text-xs text-text-muted">
        Not enough discovery history to show a trend.
      </p>
    );
  }

  const chartData = jobs.map((j, idx) => ({
    idx: idx + 1,
    hosts: j.hosts_found ?? 0,
    label: j.started_at ? formatRelativeTime(j.started_at) : `Run ${idx + 1}`,
  }));

  const maxHosts = Math.max(...chartData.map((d) => d.hosts), 1);

  return (
    <div>
      <p className="text-xs text-text-muted mb-2">
        Hosts found per discovery run (last {jobs.length})
      </p>
      <ResponsiveContainer width="100%" height={80}>
        <AreaChart
          data={chartData}
          margin={{ top: 4, right: 4, left: -30, bottom: 0 }}
        >
          <defs>
            <linearGradient id="hostCountGrad" x1="0" y1="0" x2="0" y2="1">
              <stop
                offset="5%"
                stopColor="var(--color-accent, #3b82f6)"
                stopOpacity={0.3}
              />
              <stop
                offset="95%"
                stopColor="var(--color-accent, #3b82f6)"
                stopOpacity={0}
              />
            </linearGradient>
          </defs>
          <YAxis
            domain={[0, maxHosts + 1]}
            allowDecimals={false}
            tick={{ fontSize: 9, fill: "var(--color-text-muted, #6b7280)" }}
            axisLine={false}
            tickLine={false}
          />
          <XAxis dataKey="idx" hide />
          <Tooltip
            contentStyle={{
              backgroundColor: "var(--color-surface-raised, #1e293b)",
              border: "1px solid var(--color-border, #334155)",
              borderRadius: 6,
              fontSize: 11,
            }}
            labelFormatter={(_, payload) => payload?.[0]?.payload?.label ?? ""}
            formatter={(value) => [value as number, "Hosts found"]}
          />
          <Area
            type="monotone"
            dataKey="hosts"
            stroke="var(--color-accent, #3b82f6)"
            fill="url(#hostCountGrad)"
            strokeWidth={1.5}
            dot={false}
          />
        </AreaChart>
      </ResponsiveContainer>
    </div>
  );
}
