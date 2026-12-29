import { render } from "@testing-library/react";
import { expect, it } from "vitest";
import { DEVICE_TYPE_META, DEVICE_TYPES } from "../../lib/device-types";
import { HostType } from "./host-type";

it.each(DEVICE_TYPES.filter((type) => type !== "unknown"))("shows the icon beside the %s label", (type) => {
  const { container } = render(<HostType type={type} />);
  expect(container).toHaveTextContent(DEVICE_TYPE_META[type].label);
  expect(container.querySelector("svg")).toHaveAttribute("aria-hidden", "true");
});

it.each([undefined, "unknown" as const])("shows only a dash for %s", (type) => {
  const { container } = render(<HostType type={type} />);
  expect(container).toHaveTextContent(/^—$/);
  expect(container.querySelector("svg")).toBeNull();
});
