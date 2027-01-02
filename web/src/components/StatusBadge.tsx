import { LABEL_SHAPE, LABEL_TONE } from "@/components/TrackerLabel";
import { cn } from "@/lib/cn";

import type { LabelTone } from "@/components/TrackerLabel";
import type { Status } from "@/lib/account-status";

const STATUS_TONE: Record<Status, LabelTone> = {
  Active: "done",
  Invited: "progress",
  Expired: "warning",
  Disabled: "idle",
  Revoked: "idle",
};

export interface StatusBadgeProps {
  status: Status;
}

/** Shows where a person, a service account, or a token stands, as a label in the tone of that status. */
export function StatusBadge({ status }: StatusBadgeProps) {
  return <span className={cn(LABEL_SHAPE, LABEL_TONE[STATUS_TONE[status]])}>{status}</span>;
}
