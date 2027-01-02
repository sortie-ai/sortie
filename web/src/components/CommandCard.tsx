import { useEffect, useRef, useState } from "react";

import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";

const COPIED_MS = 1_500;

interface CommandCardProps {
  label: string;
  text: string;
  /** The accessible name of the copy button, which shows a shorter word. */
  action: string;
  /** Breaks the text over lines anywhere, for a value that has to be seen whole. */
  isWrapping?: boolean;
  /** Called after each try; when neither way of copying worked, the text is left selected. */
  onCopy?: (hasCopied: boolean) => void;
}

/** Shows a command or configuration lines under a label, with a button that copies them. */
export function CommandCard({ label, text, action, isWrapping = false, onCopy }: CommandCardProps) {
  const [isCopied, setIsCopied] = useState(false);
  const textRef = useRef<HTMLPreElement>(null);

  useEffect(() => {
    if (!isCopied) {
      return;
    }
    const timer = window.setTimeout(() => setIsCopied(false), COPIED_MS);
    return () => window.clearTimeout(timer);
  }, [isCopied]);

  const finish = (hasCopied: boolean) => {
    setIsCopied(hasCopied);
    onCopy?.(hasCopied);
  };

  const handleCopy = async () => {
    try {
      // Over plain HTTP from another machine there is no clipboard, so this throws as a refusal does.
      await navigator.clipboard.writeText(text);
      finish(true);
    } catch {
      if (textRef.current !== null) {
        window.getSelection()?.selectAllChildren(textRef.current);
      }
      // The older command copies the selection, and works where there is no clipboard.
      finish(document.execCommand("copy"));
    }
  };

  return (
    <div className="flex min-w-0 flex-col gap-xxs rounded-lg border border-line bg-surface py-xs pr-xs pl-sm">
      <div className="flex items-center justify-between gap-sm">
        <span className="text-body-sm font-medium text-ink-muted">{label}</span>
        <Button
          variant="ghost"
          aria-label={action}
          className="h-lg! shrink-0 px-xs! text-body-sm!"
          onClick={() => void handleCopy()}
        >
          {isCopied ? "Copied" : "Copy"}
        </Button>
        {/* The button keeps its name, so a screen reader hears of the copy here. */}
        <span role="status" className="sr-only">
          {isCopied ? "Copied" : ""}
        </span>
      </div>
      <pre
        ref={textRef}
        className={cn(
          "pr-xs pb-xxs font-mono text-body-md text-ink",
          isWrapping ? "break-all whitespace-pre-wrap" : "overflow-x-auto",
        )}
      >
        {text}
      </pre>
    </div>
  );
}
