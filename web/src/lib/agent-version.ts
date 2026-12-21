// How an agent's version stands against the panel's (protocol/PROTOCOL.md §9). The hub decides;
// this only says it to people. A host is never refused for its version.
export type Compat = "ok" | "behind" | "ahead" | "unknown";

/** An agent from before a method answers `unknown method`: the panel then says to update it. */
export const methodMissing = (error: unknown) =>
  error instanceof Error && error.message.includes("unknown method");

export const compatNotice = (compat: Compat | undefined, version?: string) => {
  const v = version ? ` (${version})` : "";
  if (compat === "behind") {
    return `This host's agent${v} is older than the panel: update it. Some features may be missing.`;
  }
  if (compat === "ahead") {
    return `This host's agent${v} is newer than the panel: update the panel first.`;
  }
  return null;
};
