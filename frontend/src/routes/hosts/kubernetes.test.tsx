import { render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { KubernetesSection } from "./kubernetes";
import type { HostResponse } from "./types";

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, search }: { children: React.ReactNode; search: { hostId: string } }) =>
    <a href={"/hosts?hostId=" + search.hostId}>{children}</a>,
}));

const node = { id: "a", ip_address: "192.0.2.1", display_name: "alpha.example", role: "control_plane" } as const;
const address = { id: "b", ip_address: "192.0.2.2", display_name: "api.example", role: "cluster_address" } as const;
const names = ["*.k8s.example", "a.k8s.example", "b.k8s.example"];

it("links the active node, API and all the service names", () => {
  const host: HostResponse = {
    is_vip: true,
    kubernetes_role: "service_address",
    kubernetes: { name: address.display_name, members: [node, address], answering_node: node },
    name_candidates: names.map((name) => ({ source: "dns_zone", name })),
  };
  render(<KubernetesSection host={host} />);
  expect(screen.getByText("Kubernetes cluster api.example")).toBeInTheDocument();
  expect(screen.getByText("Answers for this address")).toBeInTheDocument();
  expect(screen.getByRole("link", { name: /alpha.example/ })).toHaveAttribute("href", "/hosts?hostId=a");
  expect(screen.getByRole("link", { name: /api.example/ })).toHaveAttribute("href", "/hosts?hostId=b");
  for (const name of names) expect(screen.getByText(name)).toBeInTheDocument();
});

it("shows a worker without inventing a cluster name", () => {
  render(<KubernetesSection host={{ kubernetes_role: "worker", kubernetes: { members: [node] } }} />);
  expect(screen.getByText("Kubernetes cluster")).toBeInTheDocument();
  expect(screen.getByText("Worker")).toBeInTheDocument();
  expect(screen.queryByText("Service names")).toBeNull();
});
