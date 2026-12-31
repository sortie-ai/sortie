import { Panel } from "@/components/Panel";
import { ServedText } from "@/components/ServedText";
import { cn } from "@/lib/cn";

import { AttentionItem } from "./AttentionItem";
import { attentionNavKey } from "./rows";

import type { AttentionItemResponse } from "@/api/types.gen";

export interface AttentionListProps {
  /** The unacknowledged items, one group per heading. */
  groups: readonly (readonly AttentionItemResponse[])[];
  now: number;
  selectedKey: string | undefined;
  showSelection: boolean;
  pending: ReadonlySet<string>;
  onOpen: (item: AttentionItemResponse) => void;
  onAcknowledge: (item: AttentionItemResponse) => void;
}

/** Draws the groups and their items in the order given. */
export function AttentionList({
  groups,
  now,
  selectedKey,
  showSelection,
  pending,
  onOpen,
  onAcknowledge,
}: AttentionListProps) {
  return (
    <Panel title="Needs attention" meta="critical first, then by oldest item">
      <div className="divide-y divide-line overflow-hidden rounded-xl border border-line bg-canvas md:grid md:grid-cols-[minmax(0,1fr)_max-content_max-content]">
        {groups.map((items) => (
          <section
            key={items[0].group_text}
            className="md:col-span-full md:grid md:grid-cols-subgrid"
          >
            <h3 className="col-span-full flex items-baseline gap-x-sm border-b border-line bg-surface px-md py-xs">
              <span
                className={cn(
                  "text-body-md font-bold",
                  items[0].severity === "critical" ? "text-error" : "text-warning",
                )}
              >
                <ServedText text={items[0].group_text} isPlain />
              </span>
              <span className="text-body-sm text-ink-muted tabular-nums">{items.length}</span>
            </h3>
            <ul className="divide-y divide-line md:col-span-full md:grid md:grid-cols-subgrid">
              {items.map((item) => {
                const navKey = attentionNavKey(item.id);
                return (
                  <AttentionItem
                    key={item.id}
                    item={item}
                    navKey={navKey}
                    now={now}
                    isSelected={selectedKey === navKey}
                    showSelection={showSelection}
                    isPending={pending.has(item.id)}
                    onOpen={onOpen}
                    onAcknowledge={onAcknowledge}
                  />
                );
              })}
            </ul>
          </section>
        ))}
      </div>
    </Panel>
  );
}
