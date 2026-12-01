import { IconEye, IconEyeOff, IconLock } from "@tabler/icons-react";
import { useState } from "react";
import type { ComponentProps } from "react";

import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group";

/** Password field with a lock icon and a show/hide toggle. */
export const PasswordInput = (
  props: Omit<ComponentProps<typeof InputGroupInput>, "type">
) => {
  const [shown, setShown] = useState(false);
  return (
    <InputGroup>
      <InputGroupAddon>
        <IconLock />
      </InputGroupAddon>
      <InputGroupInput {...props} type={shown ? "text" : "password"} />
      <InputGroupAddon align="inline-end">
        <InputGroupButton
          aria-label={shown ? "Hide password" : "Show password"}
          aria-pressed={shown}
          onClick={() => setShown((s) => !s)}
          size="icon-xs"
        >
          {shown ? <IconEyeOff /> : <IconEye />}
        </InputGroupButton>
      </InputGroupAddon>
    </InputGroup>
  );
};
