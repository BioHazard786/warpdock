import { useQuery } from "@tanstack/react-query";
import { useId, useState } from "react";

import { RadioCards } from "@/components/radio-cards";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ButtonGroup } from "@/components/ui/button-group";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Field,
  FieldLabel,
  FieldLegend,
  FieldSet,
} from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { stacksQuery } from "@/lib/queries";

export interface StackGrant {
  agentId: string;
  stack: string;
}

const STACK_NAME = /^[a-z0-9][a-z0-9_-]*$/u;

const MODES = [
  { label: "All stacks", value: "all" },
  { label: "Only these", value: "some" },
] as const;

/** The stacks of one host: those it runs, and any granted that it does not (yet). */
const HostStacks = ({
  agentId,
  name,
  stacks,
  value,
  onChange,
}: {
  agentId: string;
  name: string;
  stacks: { elevated?: boolean; name: string }[];
  value: StackGrant[];
  onChange: (value: StackGrant[]) => void;
}) => {
  const id = useId();
  const [added, setAdded] = useState("");
  const granted = value.filter((g) => g.agentId === agentId);
  const names = [
    ...new Set([...stacks.map((s) => s.name), ...granted.map((g) => g.stack)]),
  ].toSorted();
  const set = (stack: string, on: boolean) => {
    const rest = value.filter(
      (g) => !(g.agentId === agentId && g.stack === stack)
    );
    onChange(on ? [...rest, { agentId, stack }] : rest);
  };
  const canAdd = STACK_NAME.test(added);
  const add = () => {
    if (canAdd) {
      set(added, true);
      setAdded("");
    }
  };
  return (
    <FieldSet>
      <FieldLegend variant="label">{name}</FieldLegend>
      {names.map((stack) => (
        <Field key={stack} orientation="horizontal">
          <Checkbox
            checked={granted.some((g) => g.stack === stack)}
            id={`${id}-${stack}`}
            onCheckedChange={(on) => set(stack, on === true)}
          />
          <FieldLabel className="font-mono" htmlFor={`${id}-${stack}`}>
            {stack}
          </FieldLabel>
          {stacks.find((s) => s.name === stack)?.elevated ? (
            <Badge variant="destructive">can control the host</Badge>
          ) : null}
        </Field>
      ))}
      <ButtonGroup className="w-full">
        <Input
          aria-label={`Another stack on ${name}`}
          onChange={(e) => setAdded(e.target.value)}
          // Inside another form: Enter must add the name, not submit it.
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.nativeEvent.isComposing) {
              e.preventDefault();
              add();
            }
          }}
          placeholder="a stack still to be created"
          value={added}
        />
        <Button
          disabled={!canAdd}
          onClick={add}
          type="button"
          variant="outline"
        >
          Add
        </Button>
      </ButtonGroup>
    </FieldSet>
  );
};

const Hosts = ({
  value,
  onChange,
}: {
  value: StackGrant[];
  onChange: (value: StackGrant[]) => void;
}) => {
  const { data: hosts, error } = useQuery(stacksQuery);
  if (error) {
    return <p className="text-destructive">{error.message}</p>;
  }
  if (!hosts) {
    return <Skeleton className="h-24 w-full" />;
  }
  return hosts.map((h) => (
    <HostStacks
      agentId={h.id}
      key={h.id}
      name={h.name}
      onChange={onChange}
      stacks={h.stacks}
      value={value}
    />
  ));
};

/** Which stacks a member sees: null for all of them. */
export const StackAccess = ({
  value,
  onChange,
}: {
  value: StackGrant[] | null;
  onChange: (value: StackGrant[] | null) => void;
}) => (
  <div className="flex flex-col gap-4">
    <RadioCards
      className="sm:grid-cols-2"
      label="Stacks"
      onChange={(mode) => onChange(mode === "all" ? null : (value ?? []))}
      options={MODES}
      value={value ? "some" : "all"}
    />
    {value ? <Hosts onChange={onChange} value={value} /> : null}
  </div>
);
