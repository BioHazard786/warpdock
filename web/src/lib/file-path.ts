const MAX_DEPTH = 5;

/** Same rule as the agent's stack.FilePath: a clean relative path, outside .git and set-aside data. */
export const isFilePath = (name: string): boolean => {
  if (name.includes("\\") || name.startsWith("/")) {
    return false;
  }
  const parts = name.split("/");
  return (
    parts.length <= MAX_DEPTH &&
    parts.every(
      (p) =>
        p !== "" &&
        p !== "." &&
        p !== ".." &&
        p !== ".git" &&
        !(
          p.startsWith(".") &&
          (p.includes(".failed-") || p.includes(".replaced-"))
        )
    )
  );
};
