import { describe, expect, it } from "vitest";
import { z } from "zod";

import { boundedInt, fieldErrors } from "./form-errors";

describe(fieldErrors, () => {
  it("is undefined for valid input", () => {
    expect(fieldErrors(z.string().safeParse("ok"))).toBeUndefined();
  });

  it("names nested and array fields the way TanStack Form does, first message wins", () => {
    const schema = z.object({
      list: z.array(z.object({ name: z.string().min(1, "Required") })),
      title: z
        .string()
        .min(3, "Too short")
        .regex(/^[a-z]+$/u, "Letters only"),
    });
    expect(
      fieldErrors(schema.safeParse({ list: [{ name: "" }], title: "1" }))
    ).toStrictEqual({
      fields: { "list[0].name": "Required", title: "Too short" },
    });
  });

  it("lets the caller rename fields, and keeps errors without a field on the form", () => {
    const schema = z.object({ config: z.object({ host: z.string() }) });
    expect(
      fieldErrors(schema.safeParse({ config: {} }), (path) =>
        String(path.at(-1))
      )?.fields
    ).toHaveProperty("host");
    expect(fieldErrors(z.never({ error: "Nope" }).safeParse(1))).toStrictEqual({
      fields: {},
      form: "Nope",
    });
  });
});

describe(boundedInt, () => {
  const message = (value: number) =>
    boundedInt(1, 10).safeParse(value).error?.issues[0].message;

  it("explains what is wrong in plain words", () => {
    expect(message(5)).toBeUndefined();
    expect(message(Number.NaN)).toBe("Enter a number");
    expect(message(1.5)).toBe("Whole numbers only");
    expect(message(0)).toBe("Must be at least 1");
    expect(message(11)).toBe("Must be at most 10");
  });
});
