import { describe, expect, it } from "vitest";

import fixture from "../../../protocol/fixtures/secret-envelope.json";
import { openSecret, sealSecret } from "./secrets";

describe(openSecret, () => {
  it("opens the shared fixture written by node:crypto (and read by the Go engine)", async () => {
    await expect(openSecret(fixture.keyText, fixture.envelope)).resolves.toBe(
      fixture.plaintext
    );
  });

  it("round-trips with a fresh nonce each time", async () => {
    const a = await sealSecret("k", "hello");
    const b = await sealSecret("k", "hello");
    expect(a).not.toBe(b);
    expect(a.startsWith("v1:")).toBe(true);
    await expect(openSecret("k", a)).resolves.toBe("hello");
  });

  it("rejects a wrong key or a tampered envelope", async () => {
    await expect(openSecret("other", fixture.envelope)).rejects.toThrow();
    const tampered = `${fixture.envelope.slice(0, -2)}AA`;
    await expect(openSecret(fixture.keyText, tampered)).rejects.toThrow();
    await expect(openSecret(fixture.keyText, "garbage")).rejects.toThrow();
  });
});
