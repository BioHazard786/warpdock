import {
  createCsrfMiddleware,
  createMiddleware,
  createStart,
} from "@tanstack/react-start";
import { setResponseHeader } from "@tanstack/react-start/server";

import { securityHeaders } from "@/server/security-headers";

// Defining createStart replaces Start's default CSRF protection, so it is listed explicitly.
const csrf = createCsrfMiddleware({
  filter: (ctx) => ctx.handlerType === "serverFn",
});

const headers = createMiddleware().server(({ next }) => {
  const nonce = Buffer.from(
    crypto.getRandomValues(new Uint8Array(16))
  ).toString("base64");
  const values = securityHeaders(nonce, process.env.NODE_ENV === "production");
  for (const [name, value] of Object.entries(values)) {
    setResponseHeader(name, value);
  }
  return next({ context: { nonce } });
});

type BunRequest = Request & {
  runtime?: {
    bun?: { server?: { timeout: (req: Request, seconds: number) => void } };
  };
};

// Bun closes a response that is silent for 10 s. A plan or deploy waits on the host for minutes
// (the hub allows 10 and 30) and a busy host is slow to list files, so server functions and the API
// may stay open; the hub times them out.
const longRequests = createMiddleware().server(
  ({ handlerType, next, request }) => {
    if (
      handlerType === "serverFn" ||
      new URL(request.url).pathname.startsWith("/api/v1/")
    ) {
      (request as BunRequest).runtime?.bun?.server?.timeout(request, 0);
    }
    return next();
  }
);

export const startInstance = createStart(() => ({
  requestMiddleware: [csrf, headers, longRequests],
}));
