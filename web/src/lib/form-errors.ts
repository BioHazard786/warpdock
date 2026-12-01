import { z } from "zod";

type Path = readonly PropertyKey[];

/** TanStack Form's name for a Zod path: components[0].displayName. */
const fieldName = (path: Path) =>
  path.reduce<string>((name, part) => {
    if (typeof part === "number") {
      return `${name}[${part}]`;
    }
    return name ? `${name}.${String(part)}` : String(part);
  }, "");

export interface FormErrors {
  fields: Record<string, string>;
  form?: string;
}

/** A Zod result as TanStack Form errors: the first message per field, undefined when valid. */
export const fieldErrors = (
  result: z.ZodSafeParseResult<unknown>,
  rename: (path: Path) => string = fieldName
): FormErrors | undefined => {
  if (result.success) {
    return undefined;
  }
  const errors: FormErrors = { fields: {} };
  for (const issue of result.error.issues) {
    const name = issue.path.length ? rename(issue.path) : "";
    if (name) {
      errors.fields[name] ??= issue.message;
    } else {
      errors.form ??= issue.message;
    }
  }
  return errors;
};

/** Whole number in a range, with messages a person can act on. */
export const boundedInt = (min: number, max: number) =>
  z
    .number({ error: "Enter a number" })
    .int({ error: "Whole numbers only" })
    .min(min, { error: `Must be at least ${min}` })
    .max(max, { error: `Must be at most ${max}` });
