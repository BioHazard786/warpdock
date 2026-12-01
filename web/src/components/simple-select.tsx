import { cn } from "cn";
import type { ReactNode } from "react";

import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";

interface Option {
  label: string;
  value: string;
}

export const SimpleSelect = ({
  className,
  icon,
  id,
  label,
  onChange,
  options,
  value,
}: {
  className?: string;
  icon?: ReactNode;
  id: string;
  /** Accessible name when there is no visible <Label htmlFor={id}>. */
  label?: string;
  onChange: (value: string) => void;
  options: readonly Option[];
  value: string;
}) => (
  <Select
    items={options}
    onValueChange={(v) => v !== null && onChange(String(v))}
    value={value}
  >
    <SelectTrigger
      aria-label={label}
      className={cn("w-full", className)}
      id={id}
    >
      {icon}
      <SelectValue />
    </SelectTrigger>
    <SelectContent>
      <SelectGroup>
        {options.map((o) => (
          <SelectItem key={o.value} value={o.value}>
            {o.label}
          </SelectItem>
        ))}
      </SelectGroup>
    </SelectContent>
  </Select>
);
