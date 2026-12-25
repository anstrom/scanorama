import { act, render, screen } from "@testing-library/react";
import { afterAll, afterEach, beforeEach, expect, it, vi } from "vitest";
import { CertificateExpiry, CertificateTime, CertificateLifetime } from "./certificate-expiry";

// Pin a non-UTC zone so local-midnight behavior is exercised.
vi.stubEnv("TZ", "America/Los_Angeles");
afterAll(() => { vi.unstubAllEnvs(); });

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

it("colors the countdown by urgency and turns red the moment it expires", () => {
  const soon = new Date(Date.parse(start) + 3_000).toISOString();
  render(<CertificateExpiry value={soon} />);
  const time = screen.getByText("3s");
  expect(time).toHaveClass("text-danger");
  act(() => { vi.advanceTimersByTime(3000); });
  expect(screen.getByText(/recheck needed/)).toHaveClass("text-danger");
});

it("rounds the countdown down and normalizes dateTime to UTC ISO", () => {
  vi.setSystemTime(new Date("2026-01-01T00:00:00Z"));
  // 23h 59m 59.5s left: must read hours, not "1d 0h".
  const value = "2026-01-01T23:59:59.5+00:00";
  render(<CertificateExpiry value={value} />);
  expect(screen.getByText("23h 59m")).toBeInTheDocument();
  expect(document.querySelector("time")).toHaveAttribute("datetime", "2026-01-01T23:59:59.500Z");
});

it("says how long ago the certificate was observed, and when that is stale", () => {
  const later = "2026-02-01T00:00:00Z";
  const { rerender } = render(<CertificateExpiry value={later} observed="2025-12-30T23:59:59Z" />);
  expect(screen.getByText("observed 2d ago")).not.toHaveClass("text-warning");
  rerender(<CertificateExpiry value={later} observed="2025-12-23T23:59:59Z" />);
  expect(screen.getByText("observed 9d ago, stale")).toHaveClass("text-warning");
});

it("marks the observation stale while an expired certificate stays on screen", () => {
  const sevenDaysLessAMinute = new Date(Date.parse(start) - 7 * 86_400_000 + 60_000).toISOString();
  render(<CertificateExpiry value="2025-12-01T00:00:00Z" observed={sevenDaysLessAMinute} />);
  expect(screen.getByText("observed 6d ago")).not.toHaveClass("text-warning");
  act(() => { vi.advanceTimersByTime(120_000); });
  expect(screen.getByText("observed 7d ago, stale")).toHaveClass("text-warning");
});

it("says when the observation time is unknown", () => {
  render(<CertificateExpiry value="2026-02-01T00:00:00Z" />);
  expect(screen.getByText("observation time unknown")).toBeInTheDocument();
});

it("shows UTC as text, not only on hover", () => {
  render(<CertificateTime value={end} />);
  expect(screen.getByText(/\(2026-01-02 00:00:01 UTC\)/)).toBeInTheDocument();
});

it("counts down an hour-long certificate to the second", () => {
  const hourLater = "2026-01-02T00:59:59Z";
  render(<><CertificateLifetime start={start} end={hourLater} /><CertificateExpiry value={hourLater} /></>);
  expect(screen.getByText("Lifetime: 1h 0m")).toBeInTheDocument();
  act(() => { vi.advanceTimersByTime(1000); });
  expect(screen.getByText("59m 59s")).toBeInTheDocument();
});

it("follows a replacement that arrives before the old certificate expires", () => {
  const { rerender } = render(<CertificateExpiry value="2026-01-02T00:59:59Z" observed={start} />);
  expect(screen.getByText("1h 0m")).toBeInTheDocument();
  rerender(<CertificateExpiry value="2026-01-04T23:59:59Z" observed={start} />);
  expect(screen.getByText("3d 0h")).toBeInTheDocument();
});
