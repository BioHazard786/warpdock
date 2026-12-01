import { REGEXP_ONLY_DIGITS } from "input-otp";
import { Fragment, useRef } from "react";
import type { ComponentProps } from "react";

import {
  InputOTP,
  InputOTPGroup,
  InputOTPSeparator,
  InputOTPSlot,
} from "@/components/ui/input-otp";

const LENGTH = 6;
const HALVES = [
  [0, 1, 2],
  [3, 4, 5],
];

/** Six-digit authenticator code; submits its form once the last digit is in. */
export const OtpField = ({
  invalid = false,
  ...props
}: Pick<ComponentProps<typeof InputOTP>, "autoFocus" | "disabled"> & {
  id: string;
  invalid?: boolean;
  name: string;
}) => {
  const input = useRef<HTMLInputElement>(null);
  return (
    <InputOTP
      aria-invalid={invalid ? true : undefined}
      autoComplete="one-time-code"
      inputMode="numeric"
      maxLength={LENGTH}
      onComplete={() => input.current?.form?.requestSubmit()}
      pattern={REGEXP_ONLY_DIGITS}
      ref={input}
      required
      {...props}
    >
      {HALVES.map((slots, i) => (
        <Fragment key={slots[0]}>
          {i > 0 ? <InputOTPSeparator /> : null}
          <InputOTPGroup>
            {slots.map((slot) => (
              <InputOTPSlot
                aria-invalid={invalid ? true : undefined}
                className="size-10 font-mono text-base"
                index={slot}
                key={slot}
              />
            ))}
          </InputOTPGroup>
        </Fragment>
      ))}
    </InputOTP>
  );
};
