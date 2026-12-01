import { cn } from "cn";
import { useId } from "react";

import {
  Field,
  FieldContent,
  FieldDescription,
  FieldLabel,
  FieldTitle,
} from "@/components/ui/field";
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group";

/** Pick one of a few options, each a clickable card with an optional explanation. */
export const RadioCards = <T extends string>({
  className,
  label,
  onChange,
  options,
  value,
}: {
  className?: string;
  label: string;
  onChange: (value: T) => void;
  options: readonly { description?: string; label: string; value: T }[];
  value: T;
}) => {
  const id = useId();
  return (
    <RadioGroup
      aria-label={label}
      className={cn("sm:grid-cols-3", className)}
      onValueChange={(v) => onChange(v as T)}
      value={value}
    >
      {options.map((o) => (
        <FieldLabel htmlFor={`${id}-${o.value}`} key={o.value}>
          <Field orientation="horizontal">
            <FieldContent>
              <FieldTitle>{o.label}</FieldTitle>
              {o.description ? (
                <FieldDescription>{o.description}</FieldDescription>
              ) : null}
            </FieldContent>
            <RadioGroupItem id={`${id}-${o.value}`} value={o.value} />
          </Field>
        </FieldLabel>
      ))}
    </RadioGroup>
  );
};
