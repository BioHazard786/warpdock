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
  size,
  value,
}: {
  className?: string;
  icon?: ReactNode;
  id: string;
  /** Accessible name when there is no visible <Label htmlFor={id}>. */
  label?: string;
  onChange: (value: string) => void;
  options: readonly Option[];
  size?: "sm" | "default";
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
      size={size}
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
