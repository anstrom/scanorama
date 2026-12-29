import { useState } from "react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { ConfirmControl } from "./confirm-control";

function Host({ initial }: { initial: boolean }) {
  const [confirmed, setConfirmed] = useState(initial);
  return (
    <>
      <ConfirmControl
        what="OS"
        confirmed={confirmed}
        disabled={false}
        onConfirm={() => setConfirmed(true)}
        onClear={() => setConfirmed(false)}
      />
      <button type="button" onClick={() => setConfirmed(true)}>
        Elsewhere
      </button>
    </>
  );
}

describe("ConfirmControl", () => {
  it("keeps keyboard focus when the button and the box replace each other", async () => {
    render(<Host initial={false} />);
    await userEvent.tab();
    await userEvent.keyboard("{Enter}");
    expect(screen.getByRole("checkbox", { name: "OS confirmed" })).toHaveFocus();
    await userEvent.keyboard(" ");
    expect(screen.getByRole("button", { name: "Correct · OS" })).toHaveFocus();
  });

  it("leaves focus alone when the value was confirmed elsewhere", async () => {
    render(<Host initial={false} />);
    await userEvent.click(screen.getByRole("button", { name: "Elsewhere" }));
    expect(screen.getByRole("checkbox")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Elsewhere" })).toHaveFocus();
  });
});
