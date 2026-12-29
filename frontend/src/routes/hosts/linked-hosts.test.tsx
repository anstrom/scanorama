import { render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { LinkedHosts } from "./linked-hosts";

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, search, title }: {
    children: React.ReactNode;
    to: string;
    title?: string;
    search: { hostId: string };
  }) => <a title={title} href={to + "?hostId=" + search.hostId}>{children}</a>,
}));

it("links each address to its own host and hides the row when empty", () => {
  const { rerender } = render(<LinkedHosts hosts={[
    { id: "one", ip_address: "192.0.2.1", display_name: "Lab console" },
    { id: "two", ip_address: "198.51.100.1", display_name: "198.51.100.1" },
  ]} />);
  expect(screen.getByText(/also at/)).toBeInTheDocument();
  expect(screen.getByTitle("Lab console")).toBeInTheDocument();
  expect(screen.getByRole("link", { name: "192.0.2.1" })).toHaveAttribute("href", "/hosts?hostId=one");
  expect(screen.getByRole("link", { name: "198.51.100.1" })).toHaveAttribute("href", "/hosts?hostId=two");
  expect(screen.getAllByText("198.51.100.1")).toHaveLength(1);
  rerender(<LinkedHosts hosts={[]} />);
  expect(screen.queryByText(/also at/)).toBeNull();
  rerender(<LinkedHosts />);
  expect(screen.queryByText(/also at/)).toBeNull();
});
