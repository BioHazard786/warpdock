import {
  IconAlertCircle,
  IconArrowBackUp,
  IconCircleCheck,
  IconCircleX,
  IconMoodEmpty,
  IconPlayerPause,
} from "@tabler/icons-react";
import type { Icon } from "@tabler/icons-react";
import { cn } from "cn";
import type { ComponentProps, ReactNode } from "react";

import { Alert, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@/components/ui/field";
import { Marker, MarkerContent } from "@/components/ui/marker";
import { Spinner } from "@/components/ui/spinner";
import { statusMeta, TONE_BADGE, TONE_DOT } from "@/lib/format";

/** Status dot; a down container gets a radar ping so it is findable at a glance. */
export const StatusDot = ({
  status,
  className,
}: {
  className?: string;
  status: string;
}) => {
  const { tone } = statusMeta(status);
  return (
    <span
      aria-hidden
      className={cn("relative inline-flex size-2 shrink-0", className)}
    >
      {tone === "down" ? (
        <span
          className={cn(
            "absolute inset-0 animate-ping rounded-full opacity-75",
            TONE_DOT[tone]
          )}
        />
      ) : null}
      <span className={cn("relative size-full rounded-full", TONE_DOT[tone])} />
    </span>
  );
};

/** Status as a tinted chip; pass a label to replace the default wording. */
export const StatusBadge = ({
  label,
  status,
}: {
  label?: string;
  status: string;
}) => {
  const meta = statusMeta(status);
  return <Badge className={TONE_BADGE[meta.tone]}>{label ?? meta.label}</Badge>;
};

const OUTCOMES = {
  "backed-up": {
    className: "text-up-ink",
    icon: IconCircleCheck,
    label: "Backed up",
  },
  deployed: {
    className: "text-up-ink",
    icon: IconCircleCheck,
    label: "Deployed",
  },
  failed: { className: "text-down-ink", icon: IconCircleX, label: "Failed" },
  interrupted: {
    className: "text-muted-foreground",
    icon: IconPlayerPause,
    label: "Interrupted",
  },
  "rolled-back": {
    className: "text-down-ink",
    icon: IconArrowBackUp,
    label: "Rolled back",
  },
} as const;

/** How a change ended: a tinted icon and a quiet word; on a phone the icon alone, still read out. Nothing for an outcome it does not know. */
export const OutcomeLabel = ({ outcome }: { outcome: string }) => {
  if (!Object.hasOwn(OUTCOMES, outcome)) {
    return null;
  }
  const {
    className,
    icon: Icon,
    label,
  } = OUTCOMES[outcome as keyof typeof OUTCOMES];
  return (
    <span className="text-muted-foreground flex items-center gap-1.5 text-xs">
      <Icon aria-hidden className={cn("size-3.5", className)} />
      <span className="max-sm:sr-only">{label}</span>
    </span>
  );
};

/** Serif page title + one-line subtitle, as on every warp tool. */
export const PageHeader = ({
  actions,
  description,
  title,
}: {
  actions?: ReactNode;
  description?: ReactNode;
  title: ReactNode;
}) => (
  <div className="mb-8 flex flex-wrap items-end justify-between gap-4">
    <div className="flex min-w-0 flex-col gap-2">
      <h1 className="truncate font-serif text-2xl tracking-tight sm:text-3xl">
        {title}
      </h1>
      {description ? (
        <p className="text-muted-foreground text-sm leading-relaxed text-pretty">
          {description}
        </p>
      ) : null}
    </div>
    {actions ? <div className="flex flex-wrap gap-2">{actions}</div> : null}
  </div>
);

/** Mono section label over a hairline, the family's main structural device. */
export const Section = ({
  aside,
  children,
  className,
  title,
}: {
  aside?: ReactNode;
  children: ReactNode;
  className?: string;
  title: ReactNode;
}) => (
  <section className={cn("flex min-w-0 flex-col gap-3", className)}>
    <Marker className="justify-between gap-3" variant="border">
      <MarkerContent className="font-mono text-xs tracking-wider uppercase">
        {title}
      </MarkerContent>
      {aside ? (
        <span className="text-muted-foreground flex items-center gap-2 font-mono text-xs tabular-nums">
          {aside}
        </span>
      ) : null}
    </Marker>
    {children}
  </section>
);

/** Readouts side by side, unboxed, so they share their left edge with whatever is below. */
export const StatRow = ({
  children,
  className,
}: {
  children: ReactNode;
  className?: string;
}) => (
  <div className={cn("grid grid-cols-2 gap-6 sm:grid-cols-4", className)}>
    {children}
  </div>
);

/** Readouts side by side in one panel, split by hairlines. */
export const StatGrid = ({
  children,
  className,
}: {
  children: ReactNode;
  className?: string;
}) => (
  <div
    className={cn(
      "bg-border *:bg-background grid grid-cols-2 gap-px overflow-hidden rounded-xl border *:p-4 sm:grid-cols-4",
      className
    )}
  >
    {children}
  </div>
);

/** A readout: mono label, pixel numeral, one quiet line. */
export const Stat = ({
  children,
  className,
  hint,
  label,
}: {
  children: ReactNode;
  className?: string;
  hint?: ReactNode;
  label: string;
}) => (
  <div className={cn("flex min-w-0 flex-col gap-1.5", className)}>
    <span className="text-muted-foreground font-mono text-xs tracking-wider uppercase">
      {label}
    </span>
    {/* Truncating clips, so leave room on the left for a status dot's ping. */}
    <span className="font-pixel -ml-2 h-8 truncate pl-2 text-3xl leading-8 tabular-nums">
      {children}
    </span>
    {hint ? (
      <span className="text-muted-foreground truncate text-xs">{hint}</span>
    ) : null}
  </div>
);

/** Empty state on shadcn Empty; the mood icon sets the tone (empty, sad when broken, smile when all clear). */
export const EmptyState = ({
  action,
  children,
  icon: Icon = IconMoodEmpty,
  title,
}: {
  action?: ReactNode;
  children?: ReactNode;
  icon?: Icon;
  title: string;
}) => (
  <Empty className="border border-dashed">
    <EmptyHeader>
      <EmptyMedia variant="icon">
        <Icon />
      </EmptyMedia>
      <EmptyTitle className="font-serif text-lg">{title}</EmptyTitle>
      {children ? <EmptyDescription>{children}</EmptyDescription> : null}
    </EmptyHeader>
    {action ? <EmptyContent>{action}</EmptyContent> : null}
  </Empty>
);

/** One labelled control on shadcn Field: label, control, then hint or error. */
export const LabeledField = ({
  children,
  error,
  hint,
  htmlFor,
  label,
}: {
  children: ReactNode;
  error?: string;
  hint?: ReactNode;
  htmlFor: string;
  label: string;
}) => (
  <Field data-invalid={error ? true : undefined}>
    <FieldLabel htmlFor={htmlFor}>{label}</FieldLabel>
    {children}
    {hint ? <FieldDescription>{hint}</FieldDescription> : null}
    {error ? <FieldError>{error}</FieldError> : null}
  </Field>
);

/** Form-level error as a destructive Alert; renders nothing without an error. */
export const FormError = ({ error }: { error?: string | null }) =>
  error ? (
    <Alert variant="destructive">
      <IconAlertCircle />
      <AlertTitle>{error}</AlertTitle>
    </Alert>
  ) : null;

/** Submit button that shows a spinner and locks while the form is busy. */
export const SubmitButton = ({
  busy,
  children,
  className,
  disabled = false,
  variant,
}: {
  busy: boolean;
  children: ReactNode;
  className?: string;
  disabled?: boolean;
  variant?: ComponentProps<typeof Button>["variant"];
}) => (
  <Button
    className={className}
    disabled={busy || disabled}
    type="submit"
    variant={variant}
  >
    {busy ? <Spinner data-icon="inline-start" /> : null}
    {children}
  </Button>
);
