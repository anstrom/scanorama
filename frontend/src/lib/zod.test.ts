import { afterEach, describe, expect, it, vi } from "vitest";

afterEach(() => vi.unstubAllGlobals());

describe("zod configuration", () => {
  it("loads every route schema without compiling code at runtime", async () => {
    // The server's Content Security Policy blocks `new Function`, and the
    // browser reports each attempt, including one that is caught.
    const compiled = vi.fn();
    vi.stubGlobal(
      "Function",
      new Proxy(Function, {
        construct(target, args) {
          compiled(...args);
          return Reflect.construct(target, args);
        },
      }),
    );

    const { router } = await import("../router");
    const { hostsSearchSchema } = await import("../routes/hosts/search");

    expect(router).toBeDefined();
    expect(hostsSearchSchema.parse({ q: "web" })).toMatchObject({ q: "web" });
    expect(compiled).not.toHaveBeenCalled();
  });
});
