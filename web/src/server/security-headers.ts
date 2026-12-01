// Response headers for every request. Inline <script>s carry the per-request nonce
// (TanStack Router's ssr.nonce); 'strict-dynamic' lets those scripts load the app chunks.
// Inline styles stay allowed: shadcn charts and Recharts set style attributes.
export const securityHeaders = (
  nonce: string,
  production: boolean
): Record<string, string> => {
  const headers: Record<string, string> = {
    "Permissions-Policy": "camera=(), microphone=(), geolocation=()",
    "Referrer-Policy": "strict-origin-when-cross-origin",
    "X-Content-Type-Options": "nosniff",
    "X-Frame-Options": "DENY",
  };
  if (production) {
    headers["Content-Security-Policy"] = [
      "default-src 'self'",
      `script-src 'self' 'nonce-${nonce}' 'strict-dynamic'`,
      "style-src 'self' 'unsafe-inline'",
      "img-src 'self' data:",
      "font-src 'self' data:",
      "connect-src 'self'",
      "object-src 'none'",
      "base-uri 'self'",
      "form-action 'self'",
      "frame-ancestors 'none'",
    ].join("; ");
  }
  return headers;
};
