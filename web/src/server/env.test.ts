import { afterEach, describe, expect, it, vi } from "vitest";

import { appBaseUrl, hubUrl, localAgentToken } from "./env";

describe("env", () => {
  afterEach(() => vi.unstubAllEnvs());

  it("finds the hub on WARPDOCK_HUB_PORT unless a URL is given", () => {
    vi.stubEnv("WARPDOCK_HUB_INTERNAL_URL", "");
    vi.stubEnv("WARPDOCK_HUB_PORT", "");
    expect(hubUrl()).toBe("http://127.0.0.1:8080");
    vi.stubEnv("WARPDOCK_HUB_PORT", "9100");
    expect(hubUrl()).toBe("http://127.0.0.1:9100");
    vi.stubEnv("WARPDOCK_HUB_INTERNAL_URL", "http://hub:8080/");
    expect(hubUrl()).toBe("http://hub:8080");
  });

  it("takes a strong local agent token, none, but never a weak one", () => {
    const token = `wda_${"a".repeat(43)}`;
    vi.stubEnv("WARPDOCK_AGENT_TOKEN", token);
    expect(localAgentToken()).toBe(token);
    vi.stubEnv("WARPDOCK_AGENT_TOKEN", "");
    expect(localAgentToken()).toBeUndefined();
    vi.stubEnv("WARPDOCK_AGENT_TOKEN", "secret");
    expect(localAgentToken).toThrow(/WARPDOCK_AGENT_TOKEN/u);
  });

  it("trims the public URL", () => {
    vi.stubEnv("WARPDOCK_PUBLIC_URL", "https://dock.example/");
    expect(appBaseUrl()).toBe("https://dock.example");
  });
});
