import { useCanAct } from "@/api/queries";
import { keyTip } from "@/app/key-tips";
import { ExternalLinkIcon } from "@/components/icons";
import { IssueTitleLink } from "@/components/IssueTitleLink";
import { ServedText } from "@/components/ServedText";
import { Button, buttonStyles } from "@/components/ui/button";
import { linkActionOf } from "@/components/use-attention-actions";
import { cn } from "@/lib/cn";
import { fmtAgo } from "@/lib/format";
import { rowStyles, secondLineColor } from "@/lib/rows";
import { attentionKey, markRead } from "@/lib/unread";

import type { MouseEvent } from "react";

import type { AttentionItemResponse } from "@/api/types.gen";

export interface AttentionItemProps {
  item: AttentionItemResponse;
  navKey: string;
  /** Server-clock time in epoch milliseconds that the item's age measures against. */
  now: number;
  isSelected: boolean;
  /** Whether the selected-row look shows, which it does from the first navigation key on. */
  showSelection: boolean;
  isPending: boolean;
  onOpen: (item: AttentionItemResponse) => void;
  onAcknowledge: (item: AttentionItemResponse) => void;
}

export function AttentionItem({
  item,
  navKey,
  now,
  isSelected,
  showSelection,
  isPending,
  onOpen,
  onAcknowledge,
}: AttentionItemProps) {
  const link = linkActionOf(item);
  const canAct = useCanAct();
  const key = item.display_identifier || item.issue_identifier;
  const isOpenable = Boolean(item.issue_identifier);
  const isLook = isSelected && showSelection;

  function handleClick(event: MouseEvent<HTMLLIElement>) {
    if (!isOpenable) {
      return;
    }
    if (event.target instanceof Element && event.target.closest("a, button") !== null) {
      return;
    }
    onOpen(item);
  }

  function handleLinkClick(event: MouseEvent<HTMLAnchorElement>) {
    if (isPending) {
      event.preventDefault();
      return;
    }
    markRead([attentionKey(item.id)]);
  }

  return (
    <li
      data-nav-key={navKey}
      onClick={handleClick}
      className={cn(
        "grid grid-cols-[minmax(0,1fr)] items-center gap-x-md gap-y-xxs px-md py-sm md:col-span-full md:grid-cols-subgrid",
        rowStyles(isLook, isOpenable),
      )}
    >
      <div className="min-w-0">
        {item.issue_title || key ? (
          <p className="flex min-w-0 flex-wrap items-baseline gap-x-sm">
            {item.issue_title ? (
              <span className="text-body-md font-medium text-ink">
                {item.issue_identifier ? (
                  <IssueTitleLink identifier={item.issue_identifier}>
                    {item.issue_title}
                  </IssueTitleLink>
                ) : (
                  item.issue_title
                )}
              </span>
            ) : undefined}
            {key ? (
              <span
                className={cn(
                  "text-body-sm whitespace-nowrap tabular-nums",
                  secondLineColor(isLook),
                )}
              >
                {item.issue_identifier && !item.issue_title ? (
                  <IssueTitleLink identifier={item.issue_identifier}>{key}</IssueTitleLink>
                ) : (
                  key
                )}
              </span>
            ) : undefined}
          </p>
        ) : undefined}
        <p className="text-body-md text-ink-body">
          <ServedText text={item.why_text} isPlain />
        </p>
      </div>
      <div className="flex items-center justify-between gap-md max-md:flex-row-reverse md:contents">
        <p
          className={cn(
            "text-right text-body-sm whitespace-nowrap tabular-nums",
            secondLineColor(isLook),
          )}
        >
          {item.since === null ? undefined : fmtAgo(item.since, now)}
        </p>
        <span className="flex flex-wrap gap-xs md:justify-end">
          {canAct ? (
            <Button
              variant="ghost"
              disabled={isPending}
              title={keyTip("Acknowledge", "E")}
              onClick={() => onAcknowledge(item)}
            >
              {isPending ? "Acknowledging" : "Acknowledge"}
            </Button>
          ) : undefined}
          {link === null ? undefined : (
            <a
              href={link.url}
              target="_blank"
              rel="noopener noreferrer"
              title={keyTip(link.title, "A")}
              aria-disabled={isPending}
              data-disabled={isPending ? "" : undefined}
              onClick={handleLinkClick}
              className={buttonStyles("secondary")}
            >
              <ExternalLinkIcon />
              {link.label}
            </a>
          )}
        </span>
      </div>
    </li>
  );
}
