import { describe, expect, it } from "vitest";

import { securityHeaders } from "./security-headers";

describe(securityHeaders, () => {
  it("sends a strict nonce-based CSP in production", () => {
    const h = securityHeaders("abc123", true);
    const csp = h["Content-Security-Policy"];
    expect(csp).toContain("script-src 'self' 'nonce-abc123' 'strict-dynamic'");
    expect(csp).toContain("object-src 'none'");
    expect(csp).toContain("frame-ancestors 'none'");
    expect(csp).not.toContain("unsafe-eval");
    expect(h["X-Content-Type-Options"]).toBe("nosniff");
    expect(h["Referrer-Policy"]).toBe("strict-origin-when-cross-origin");
  });

  it("leaves CSP off in development so Vite's inline HMR scripts run", () => {
    const h = securityHeaders("abc123", false);
    expect(h["Content-Security-Policy"]).toBeUndefined();
    expect(h["X-Frame-Options"]).toBe("DENY");
  });
});
