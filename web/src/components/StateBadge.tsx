import { useStateQuery } from "@/api/queries";
import { LABEL_SHAPE, LABEL_TONE } from "@/components/TrackerLabel";
import { cn } from "@/lib/cn";
import { stateToneOf } from "@/lib/state-tone";

export interface StateBadgeProps {
  state: string;
  className?: string;
}

/** Shows a tracker state as a label, spelled as the tracker does, in the tone of how far the issue has come. */
export function StateBadge({ state, className }: StateBadgeProps) {
  const { data } = useStateQuery();
  const tone = stateToneOf(state, data?.config?.tracker);
  return (
    <span className={cn(LABEL_SHAPE, LABEL_TONE[tone], className)}>
      <span className="truncate">{state}</span>
    </span>
  );
}
