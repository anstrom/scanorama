import { act, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { CertificateExpiry, CertificateTime, CertificateLifetime } from "./certificate-expiry";

const start = "2026-01-01T23:59:59Z";
const end = "2026-01-02T01:00:01+01:00";

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date(start));
});
afterEach(() => { vi.useRealTimers(); });

it("ticks through midnight and distinguishes an old observation from a confirmed expiry", () => {
  const { rerender } = render(<CertificateExpiry value={end} observed={start} />);
  expect(screen.getByText("2s")).toBeInTheDocument();
  act(() => { vi.advanceTimersByTime(1000); });
  expect(screen.getByText("1s")).toBeInTheDocument();
  act(() => { vi.advanceTimersByTime(1000); });
  expect(screen.getByText(/recheck needed/)).toBeInTheDocument();
  rerender(<CertificateExpiry value={end} observed={end} />);
  expect(screen.getByText("expired when observed")).toBeInTheDocument();
});

it("shows exact UTC on hover and computes lifetime from both offsets", () => {
  render(<><CertificateTime value={end} /><CertificateLifetime start={start} end={end} /></>);
  expect(screen.getByTitle("2026-01-02T00:00:01.000Z")).toHaveAttribute("datetime", new Date(end).toISOString());
  expect(screen.getByText("Lifetime: 2s")).toBeInTheDocument();
});

it("handles missing or invalid expiry without starting a timer", () => {
  render(<CertificateExpiry value="" />);
  expect(screen.getByText("Unknown")).toBeInTheDocument();
  expect(vi.getTimerCount()).toBe(0);
});

it("starts a fresh clock after rotation while a panel remains open", () => {
  const { rerender } = render(<CertificateExpiry value={start} />);
  act(() => { vi.advanceTimersByTime(60_000); });
  rerender(<CertificateExpiry value="2026-01-02T00:01:01Z" />);
  expect(screen.getByText("2s")).toBeInTheDocument();
});
