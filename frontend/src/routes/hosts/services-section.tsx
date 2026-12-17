import { ChevronDown, ChevronRight, FileText, ShieldCheck } from "lucide-react";
import { CertificateExpiry, CertificateTime, CertificateLifetime } from "../../components/certificate-expiry";
import { Skeleton } from "../../components";
import { cn, formatRelativeTime } from "../../lib/utils";
import type { HostWithDetails } from "./types";
import type { BannerExpansion } from "./use-banner-expansion";

function focusCertificate(node: HTMLDivElement | null) {
  node?.focus();
}

/**
 * The Overview tab's ports table with its inline banner and certificate
 * details, followed by the DNS record, port banner and TLS certificate lists.
 * `now` is the reference time for certificate expiry. The expansion state is
 * owned by the panel so it survives a switch to another tab and back.
 */
export function PortsAndServicesSection({
  host: h,
  isLoading,
  now,
  certPort,
  expansion,
}: {
  host: HostWithDetails;
  isLoading: boolean;
  now: number;
  certPort?: number;
  expansion: BannerExpansion;
}) {
  const { expandedBanners, toggleBanner, expandedRawBanners, toggleRawBanner } =
    expansion;

  return (
    <>
          {/* Ports */}
          <section>
            {(() => {
              const allPorts = h.ports ?? [];
              const openPorts = allPorts.filter((p) => p.state === "open");
              const otherPorts = allPorts.filter((p) => p.state !== "open");
              return (
                <>
                  <h3 className="text-xs font-medium text-text-primary mb-3">
                    {isLoading
                      ? "Open Ports"
                      : `Open Ports (${openPorts.length})`}
                  </h3>
                  {isLoading ? (
                    <div className="space-y-1.5">
                      {Array.from({ length: 4 }).map((_, i) => (
                        <Skeleton key={i} className="h-5 w-full rounded" />
                      ))}
                    </div>
                  ) : openPorts.length === 0 ? (
                    <p className="text-xs text-text-muted">
                      No open ports recorded.
                    </p>
                  ) : (
                    <div className="space-y-1">
                      {openPorts.map((p) => {
                        const portKey = `${p.port}-${p.protocol}`;
                        const banner = (h as HostWithDetails).banners?.find(
                          (b) => b.port === p.port && b.protocol === (p.protocol ?? "tcp"),
                        );
                        const cert = (h as HostWithDetails).certificates?.find(
                          (c) => c.port === p.port,
                        );
                        const hasBanner = !!banner;
                        const hasCert = !!cert;
                        const isExpanded = expandedBanners.has(portKey);
                        const certDaysLeft = cert?.not_after
                          ? Math.floor(
                              (new Date(cert.not_after).getTime() - now) /
                                86400000,
                            )
                          : null;
                        const certUrgent =
                          certDaysLeft !== null && certDaysLeft <= 30;
                        const certColor =
                          certDaysLeft === null
                            ? ""
                            : certDaysLeft <= 7
                              ? "text-danger"
                              : certDaysLeft <= 14
                                ? "text-[#f97316]"
                                : "text-warning";

                        return (
                          <div key={portKey}>
                            <div className="flex items-center justify-between gap-2 py-0.5">
                              <div className="flex items-center gap-2 min-w-0">
                                <span className="font-mono text-xs text-text-primary shrink-0">
                                  {p.port}
                                </span>
                                <span className="text-xs text-text-muted uppercase shrink-0">
                                  {p.protocol}
                                </span>
                                {p.service && (
                                  <span className="text-xs text-text-secondary truncate">
                                    {p.service}
                                  </span>
                                )}
                                {hasBanner && (
                                  <button
                                    type="button"
                                    title="Show banner details"
                                    onClick={() => toggleBanner(p.port!, p.protocol ?? "tcp")}
                                    className={cn(
                                      "shrink-0 flex items-center gap-0.5 px-1 py-0.5 rounded text-[10px] font-medium transition-colors",
                                      isExpanded
                                        ? "bg-accent/20 text-accent"
                                        : "bg-surface-raised text-text-muted hover:text-text-secondary",
                                    )}
                                  >
                                    <FileText className="h-2.5 w-2.5" />
                                    {isExpanded ? (
                                      <ChevronDown className="h-2.5 w-2.5" />
                                    ) : (
                                      <ChevronRight className="h-2.5 w-2.5" />
                                    )}
                                  </button>
                                )}
                                {hasCert && !hasBanner && (
                                  <button
                                    type="button"
                                    title="Show certificate details"
                                    onClick={() => toggleBanner(p.port!, p.protocol ?? "tcp")}
                                    className={cn(
                                      "shrink-0 flex items-center gap-0.5 px-1 py-0.5 rounded text-[10px] font-medium transition-colors",
                                      isExpanded
                                        ? "bg-accent/20 text-accent"
                                        : certUrgent
                                          ? "bg-warning/10 text-warning hover:bg-warning/20"
                                          : "bg-surface-raised text-text-muted hover:text-text-secondary",
                                    )}
                                  >
                                    <ShieldCheck className="h-2.5 w-2.5" />
                                    {isExpanded ? (
                                      <ChevronDown className="h-2.5 w-2.5" />
                                    ) : (
                                      <ChevronRight className="h-2.5 w-2.5" />
                                    )}
                                  </button>
                                )}
                              </div>
                              <span className="text-xs text-text-muted whitespace-nowrap shrink-0">
                                {p.last_seen
                                  ? formatRelativeTime(p.last_seen)
                                  : "—"}
                              </span>
                            </div>

                            {/* Inline banner/cert expansion */}
                            {isExpanded && (hasBanner || hasCert) && (
                              <div className="ml-4 mb-1 mt-0.5 text-xs bg-surface-raised rounded p-2 border border-border/50 space-y-1">
                                {banner && (
                                  <>
                                    {(banner.service || banner.version) && (
                                      <div className="flex items-center gap-2 flex-wrap">
                                        {banner.service && (
                                          <span className="text-text-secondary font-medium">
                                            {banner.service}
                                          </span>
                                        )}
                                        {banner.version && (
                                          <span className="text-text-muted">
                                            {banner.version}
                                          </span>
                                        )}
                                      </div>
                                    )}
                                    {banner.raw_banner && (() => {
                                      const rawKey = `raw-${portKey}`;
                                      const isRawExpanded = expandedRawBanners.has(rawKey);
                                      const maxLen = 200;
                                      const truncated =
                                        banner.raw_banner.length > maxLen &&
                                        !isRawExpanded;
                                      return (
                                        <div>
                                          <p className="font-mono text-[11px] text-text-muted break-all whitespace-pre-wrap">
                                            {truncated
                                              ? banner.raw_banner.slice(0, maxLen) + "…"
                                              : banner.raw_banner}
                                          </p>
                                          {banner.raw_banner.length > maxLen && (
                                            <button
                                              type="button"
                                              onClick={() => toggleRawBanner(rawKey)}
                                              className="text-[10px] text-accent hover:underline mt-0.5"
                                            >
                                              {isRawExpanded ? "show less" : "show more"}
                                            </button>
                                          )}
                                        </div>
                                      );
                                    })()}
                                  </>
                                )}
                                {cert && (
                                  <div className="space-y-0.5">
                                    {cert.subject_cn && (
                                      <div className="flex gap-2">
                                        <span className="text-text-muted w-14 shrink-0">CN</span>
                                        <span className="text-text-secondary break-all">
                                          {cert.subject_cn}
                                        </span>
                                      </div>
                                    )}
                                    {cert.not_after && (
                                      <div className="flex gap-2">
                                        <span className="text-text-muted w-14 shrink-0">
                                          Expires
                                        </span>
                                        <span
                                          className={cn(
                                            certDaysLeft !== null && certDaysLeft <= 30
                                              ? certColor
                                              : "text-text-secondary",
                                          )}
                                        >
                                          <CertificateTime value={cert.not_after} />{" "}
                                          (<CertificateExpiry value={cert.not_after} observed={cert.scanned_at} />)
                                        </span>
                                      </div>
                                    )}
                                    {cert.tls_version && (
                                      <div className="flex gap-2">
                                        <span className="text-text-muted w-14 shrink-0">
                                          TLS
                                        </span>
                                        <span className="text-text-secondary">
                                          {cert.tls_version}
                                        </span>
                                      </div>
                                    )}
                                  </div>
                                )}
                              </div>
                            )}
                          </div>
                        );
                      })}
                    </div>
                  )}

                  {!isLoading && otherPorts.length > 0 && (
                    <>
                      <h3 className="text-xs font-medium text-text-primary mt-5 mb-3">
                        {`Closed / Filtered (${otherPorts.length})`}
                      </h3>
                      <div className="flex flex-wrap gap-1.5">
                        {otherPorts.map((p) => (
                          <span
                            key={`${p.port}-${p.protocol}`}
                            title={`${p.protocol} · ${p.state} · last seen ${p.last_seen ? formatRelativeTime(p.last_seen) : "unknown"}`}
                            className="inline-block px-2 py-0.5 rounded bg-surface-raised text-xs font-mono text-text-muted border border-border"
                          >
                            {p.port}
                          </span>
                        ))}
                      </div>
                    </>
                  )}
                </>
              );
            })()}
          </section>

          {/* DNS Records */}
          {(h.dns_records ?? []).length > 0 && (
            <section>
              <h3 className="text-xs font-medium text-text-primary mb-3">
                DNS Records
              </h3>
              <div className="space-y-1">
                {(h.dns_records ?? []).map((rec) => (
                  <div
                    key={rec.id}
                    className="flex items-start gap-2 text-xs py-0.5"
                  >
                    <span className="text-text-muted w-10 shrink-0 font-mono">
                      {rec.record_type}
                    </span>
                    <span className="text-text-secondary font-mono break-all">
                      {rec.value}
                    </span>
                  </div>
                ))}
              </div>
            </section>
          )}

          {/* Port Banners */}
          {(h as HostWithDetails).banners &&
            (h as HostWithDetails).banners!.length > 0 && (
              <section>
                <h3 className="text-xs font-medium text-text-primary mb-3">
                  Port Banners
                </h3>
                <div className="space-y-1">
                  {(h as HostWithDetails).banners!.map((b) => (
                    <div
                      key={b.id}
                      className="text-xs border border-border/50 rounded p-2 space-y-0.5"
                    >
                      <div className="flex items-center gap-2">
                        <span className="font-mono font-semibold text-foreground">
                          {b.port}/{b.protocol}
                        </span>
                        {b.service && (
                          <span className="text-text-secondary">{b.service}</span>
                        )}
                        {b.version && (
                          <span className="text-text-muted">{b.version}</span>
                        )}
                      </div>
                      {b.raw_banner && (
                        <p className="text-text-muted font-mono break-all whitespace-pre-wrap text-[11px]">
                          {b.raw_banner}
                        </p>
                      )}
                    </div>
                  ))}
                </div>
              </section>
            )}

          {/* TLS Certificates */}
          {(h as HostWithDetails).certificates &&
            (h as HostWithDetails).certificates!.length > 0 && (
              <section>
                <h3 className="text-xs font-medium text-text-primary mb-3">
                  TLS Certificates
                </h3>
                <div className="space-y-2">
                  {(h as HostWithDetails).certificates!.map((cert) => {
                    const expiry = cert.not_after
                      ? new Date(cert.not_after)
                      : null;
                    const daysLeft = expiry
                      ? Math.floor(
                          (expiry.getTime() - now) / 86400000,
                        )
                      : null;
                    const expiryClass =
                      daysLeft === null
                        ? ""
                        : daysLeft <= 0
                          ? "text-danger"
                          : daysLeft < 30
                            ? "text-warning"
                            : "text-text-secondary";

                    return (
                      <div
                        key={cert.id}
                        tabIndex={cert.port === certPort ? -1 : undefined}
                        ref={cert.port === certPort ? focusCertificate : undefined}
                        className="text-xs border border-border/50 rounded p-2 space-y-1"
                      >
                        <div className="flex items-center justify-between">
                          <span className="font-mono font-semibold text-foreground">
                            Port {cert.port}
                          </span>
                          {cert.tls_version && (
                            <span className="text-text-muted">
                              {cert.tls_version}
                            </span>
                          )}
                        </div>
                        {cert.subject_cn && (
                          <div className="text-text-secondary">
                            CN: {cert.subject_cn}
                          </div>
                        )}
                        {cert.issuer && (
                          <div className="text-text-muted">
                            Issuer: {cert.issuer}
                          </div>
                        )}
                        {cert.not_before && (
                          <div>Valid from: <CertificateTime value={cert.not_before} /></div>
                        )}
                        {cert.not_before && cert.not_after && (
                          <CertificateLifetime start={cert.not_before} end={cert.not_after} />
                        )}
                        {cert.scanned_at && (
                          <div>Last observed: <CertificateTime value={cert.scanned_at} /></div>
                        )}
                        {cert.not_after && (
                          <div className={expiryClass}>
                            Expires:{" "}
                            <CertificateTime value={cert.not_after} />{" "}
                            (<CertificateExpiry value={cert.not_after} observed={cert.scanned_at} />)
                          </div>
                        )}
                        {cert.sans && cert.sans.length > 0 && (
                          <div className="text-text-muted break-all">
                            SANs: {cert.sans.join(", ")}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              </section>
            )}
    </>
  );
}
