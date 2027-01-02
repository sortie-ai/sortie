import { useEffect, useRef } from "react";

import { useIsAdmin } from "@/api/queries";
import { ScreenHeader } from "@/components/ScreenHeader";
import { focusMain } from "@/lib/focus-main";

import type { ReactNode } from "react";

const MESSAGE = "text-body-md text-ink-body";

export interface ScreenMessageProps {
  /** Whether a read has failed, as opposed to none having answered yet. */
  hasFailed: boolean;
}

/** Stands in for the content of a screen that has no answer to draw. */
export function ScreenMessage({ hasFailed }: ScreenMessageProps) {
  return (
    <p className={MESSAGE}>
      {hasFailed ? "Sortie is not answering. The dashboard keeps trying." : "Loading"}
    </p>
  );
}

export interface AdminOnlyProps {
  /** Heads the page for a caller who is not an administrator. */
  title: string;
  children: ReactNode;
}

/** Mounts `children` for an administrator alone, so that nobody else causes their requests. */
export function AdminOnly({ title, children }: AdminOnlyProps) {
  const isAdmin = useIsAdmin();
  const wasAdmin = useRef(isAdmin);

  // The control that held the focus leaves with the screen when the role ends.
  useEffect(() => {
    if (wasAdmin.current && !isAdmin) {
      focusMain();
    }
    wasAdmin.current = isAdmin;
  }, [isAdmin]);

  if (isAdmin) {
    return children;
  }
  return (
    <>
      <ScreenHeader title={title} />
      <p className={MESSAGE}>Only an administrator can open this page.</p>
    </>
  );
}
