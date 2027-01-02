import { cn } from "@/lib/cn";

import type { StateTone } from "@/lib/state-tone";

/** The shape every tracker label takes, a state included; its colors come on top. */
export const LABEL_SHAPE =
  "inline-flex h-5 max-w-full items-center rounded-full border px-xs align-top text-body-sm whitespace-nowrap";

export type LabelTone = StateTone | "warning";

/** The colors of a label that says how far something has come, or that it needs a person. */
export const LABEL_TONE: Record<LabelTone, string> = {
  idle: "border-line-medium bg-surface-raised text-ink-body",
  progress: "border-info-border bg-info-container text-info",
  done: "border-success-border bg-success-container text-success",
  warning: "border-warning-border bg-warning-container text-warning",
};

export interface TrackerLabelProps {
  children: string;
}

export function TrackerLabel({ children }: TrackerLabelProps) {
  return (
    <span className={cn(LABEL_SHAPE, "border-line-medium bg-canvas text-ink-body")}>
      <span className="truncate">{children}</span>
    </span>
  );
}
