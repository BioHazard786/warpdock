import { describe, expect, it } from "vitest";

import { can, ORG_ROLES } from "./access";

describe(can, () => {
  it("lets owners and admins manage members", () => {
    expect(can("owner", { member: ["create"] })).toBe(true);
    expect(can("admin", { member: ["create"] })).toBe(true);
    expect(can("editor", { member: ["create"] })).toBe(false);
  });

  it("lets editors deploy and operate stacks but not add hosts", () => {
    expect(
      can("editor", { stack: ["deploy", "operate", "logs", "exec"] })
    ).toBe(true);
    expect(can("editor", { agent: ["create"] })).toBe(false);
  });

  it("keeps viewers read-only", () => {
    expect(can("viewer", { stack: ["read", "logs"] })).toBe(true);
    expect(can("viewer", { stack: ["deploy"] })).toBe(false);
    expect(can("viewer", { stack: ["exec"] })).toBe(false);
  });

  it("shows clients their stacks but not logs, hosts or the audit log", () => {
    expect(can("client", { stack: ["read"] })).toBe(true);
    expect(can("client", { stack: ["logs"] })).toBe(false);
    expect(can("client", { agent: ["read"] })).toBe(false);
    expect(can("client", { audit: ["read"] })).toBe(false);
  });

  it("denies unknown roles", () => {
    expect(can("hacker", { stack: ["read"] })).toBe(false);
  });

  it("supports a comma-separated multi-role member", () => {
    expect(can("client,editor", { stack: ["deploy"] })).toBe(true);
  });

  it("exposes the role list for the invite form", () => {
    expect(ORG_ROLES).toEqual(["owner", "admin", "editor", "viewer", "client"]);
  });
});
