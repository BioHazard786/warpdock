import { createFormHook, createFormHookContexts } from "@tanstack/react-form";
import type { ReactNode } from "react";

import { PasswordInput } from "@/components/password-input";
import { RadioCards } from "@/components/radio-cards";
import { FormError, LabeledField } from "@/components/status";
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldError,
  FieldLabel,
  FieldLegend,
  FieldSet,
} from "@/components/ui/field";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
  InputGroupText,
  InputGroupTextarea,
} from "@/components/ui/input-group";
import { Switch } from "@/components/ui/switch";
import { Toggle } from "@/components/ui/toggle";

const { fieldContext, formContext, useFieldContext, useFormContext } =
  createFormHookContexts();

/** Value, first error and the props every text-like control shares. */
const useControl = <T,>() => {
  const field = useFieldContext<T>();
  const error = field.state.meta.errors.find(Boolean) as string | undefined;
  return {
    control: {
      "aria-invalid": error ? true : undefined,
      id: field.name,
      name: field.name,
      onBlur: field.handleBlur,
    },
    error,
    field,
  };
};

interface Labelled {
  hint?: ReactNode;
  label: string;
}

const TextField = ({
  className,
  hint,
  icon,
  label,
  placeholder,
  type = "text",
}: Labelled & {
  className?: string;
  /** Leading icon or text. */
  icon?: ReactNode;
  placeholder?: string;
  type?: "datetime-local" | "text" | "url";
}) => {
  const { control, error, field } = useControl<string>();
  return (
    <LabeledField error={error} hint={hint} htmlFor={field.name} label={label}>
      <InputGroup>
        <InputGroupInput
          {...control}
          autoComplete="off"
          className={className}
          onChange={(e) => field.handleChange(e.target.value)}
          placeholder={placeholder}
          type={type}
          value={field.state.value}
        />
        {icon ? <InputGroupAddon>{icon}</InputGroupAddon> : null}
      </InputGroup>
    </LabeledField>
  );
};

/** A bare input for places with their own layout; the label is for screen readers. */
const CompactField = ({
  className,
  label,
  placeholder,
}: {
  className?: string;
  label: string;
  placeholder?: string;
}) => {
  const { control, error, field } = useControl<string>();
  return (
    <div className="flex min-w-0 flex-1 flex-col gap-1">
      <InputGroup>
        <InputGroupInput
          {...control}
          aria-label={label}
          className={className}
          onChange={(e) => field.handleChange(e.target.value)}
          placeholder={placeholder}
          value={field.state.value}
        />
      </InputGroup>
      {error ? <FieldError>{error}</FieldError> : null}
    </div>
  );
};

const SecretField = ({
  autoComplete = "off",
  hint,
  label,
}: Labelled & { autoComplete?: string }) => {
  const { control, error, field } = useControl<string>();
  return (
    <LabeledField error={error} hint={hint} htmlFor={field.name} label={label}>
      <PasswordInput
        {...control}
        autoComplete={autoComplete}
        onChange={(e) => field.handleChange(e.target.value)}
        value={field.state.value}
      />
    </LabeledField>
  );
};

const TextareaField = ({
  className,
  hint,
  label,
  placeholder,
  rows,
}: Labelled & {
  className?: string;
  placeholder?: string;
  rows: number;
}) => {
  const { control, error, field } = useControl<string | undefined>();
  return (
    <LabeledField error={error} hint={hint} htmlFor={field.name} label={label}>
      <InputGroup>
        <InputGroupTextarea
          {...control}
          className={className}
          onChange={(e) => field.handleChange(e.target.value)}
          placeholder={placeholder}
          rows={rows}
          value={field.state.value}
        />
      </InputGroup>
    </LabeledField>
  );
};

/** Number input with an optional unit suffix (s, ms, min, days). */
const NumberField = ({ hint, label, unit }: Labelled & { unit?: string }) => {
  const { control, error, field } = useControl<number>();
  const { value } = field.state;
  return (
    <LabeledField error={error} hint={hint} htmlFor={field.name} label={label}>
      <InputGroup>
        <InputGroupInput
          {...control}
          className="font-mono tabular-nums"
          // An emptied box is NaN, which the schema reports as "Enter a number".
          onChange={(e) => field.handleChange(e.target.valueAsNumber)}
          type="number"
          value={Number.isNaN(value) ? "" : value}
        />
        {unit ? (
          <InputGroupAddon align="inline-end">
            <InputGroupText>{unit}</InputGroupText>
          </InputGroupAddon>
        ) : null}
      </InputGroup>
    </LabeledField>
  );
};

/** shadcn's horizontal switch row: label and description beside the control. */
const SwitchField = ({
  description,
  label,
}: {
  description?: ReactNode;
  label: string;
}) => {
  const { field } = useControl<boolean>();
  return (
    <Field orientation="horizontal">
      <FieldContent>
        <FieldLabel htmlFor={field.name}>{label}</FieldLabel>
        {description ? (
          <FieldDescription>{description}</FieldDescription>
        ) : null}
      </FieldContent>
      <Switch
        checked={field.state.value}
        id={field.name}
        onCheckedChange={field.handleChange}
      />
    </Field>
  );
};

const RadioField = ({
  className,
  label,
  options,
}: {
  className?: string;
  label: string;
  options: readonly { description?: string; label: string; value: string }[];
}) => {
  const { error, field } = useControl<string>();
  return (
    <Field data-invalid={error ? true : undefined}>
      <FieldLabel>{label}</FieldLabel>
      <RadioCards
        className={className}
        label={label}
        onChange={field.handleChange}
        options={options}
        value={field.state.value}
      />
      {error ? <FieldError>{error}</FieldError> : null}
    </Field>
  );
};

/** Multi-select as toggle chips. */
const ChipsField = ({
  description,
  items,
  legend,
}: {
  description: string;
  items: { icon?: ReactNode; id: string; label: ReactNode }[];
  legend: string;
}) => {
  const { error, field } = useControl<string[]>();
  const selected = field.state.value;
  return (
    <FieldSet>
      <FieldLegend variant="label">{legend}</FieldLegend>
      <FieldDescription>{description}</FieldDescription>
      <div className="flex flex-wrap gap-2">
        {items.map((it) => (
          <Toggle
            key={it.id}
            onPressedChange={(on) =>
              field.handleChange(
                on ? [...selected, it.id] : selected.filter((x) => x !== it.id)
              )
            }
            pressed={selected.includes(it.id)}
            size="sm"
            variant="outline"
          >
            {it.icon}
            {it.label}
          </Toggle>
        ))}
      </div>
      {error ? <FieldError>{error}</FieldError> : null}
    </FieldSet>
  );
};

/** Errors that belong to no single field. */
const FormErrors = () => {
  const form = useFormContext();
  return (
    <form.Subscribe
      selector={(s) => s.errors.find((e) => typeof e === "string")}
    >
      {(error) => <FormError error={error as string | undefined} />}
    </form.Subscribe>
  );
};

export const { useAppForm, withForm } = createFormHook({
  fieldComponents: {
    ChipsField,
    CompactField,
    NumberField,
    RadioField,
    SecretField,
    SwitchField,
    TextField,
    TextareaField,
  },
  fieldContext,
  formComponents: { FormErrors },
  formContext,
});

/** After a rejected submit, take the user to the first field that needs attention. */
export const focusFirstError = () => {
  requestAnimationFrame(() => {
    document.querySelector<HTMLElement>('form [aria-invalid="true"]')?.focus();
  });
};
