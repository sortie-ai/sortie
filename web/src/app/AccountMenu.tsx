import { useCallback } from "react";

import { reportSignedOut, setSigningOut } from "@/api/access";
import { ApiError, signOut } from "@/api/client";
import { useStateQuery } from "@/api/queries";
import { UserRoundIcon } from "@/components/icons";
import { toast } from "@/components/toaster";
import { buttonStyles } from "@/components/ui/button";
import { Menu, MenuItem, MenuPopup, MenuSeparator, MenuTrigger } from "@/components/ui/menu";
import { failureMessage } from "@/components/use-attention-actions";

import type { CallerResponse } from "@/api/types.gen";

const UNCONFIRMED = "Sortie did not answer. You may still be signed in.";

const ROLE_WORDS: Record<CallerResponse["role"], string> = {
  admin: "Administrator",
  operator: "Operator",
  viewer: "Viewer",
};

/** Ends this tab's session, and toasts the reason when the session stands. */
export function useSignOut(): () => Promise<void> {
  return useCallback(async () => {
    setSigningOut(true);
    try {
      await signOut();
      reportSignedOut();
    } catch (error) {
      // A 401 means the session is already gone, which the client has reported.
      if (!(error instanceof ApiError && error.status === 401)) {
        const isAnswered = error instanceof ApiError && error.serverMessage !== null;
        toast(isAnswered ? failureMessage(error) : UNCONFIRMED, "", { variant: "error" });
      }
    } finally {
      setSigningOut(false);
    }
  }, []);
}

export function AccountMenu() {
  const caller = useStateQuery().data?.caller;
  const handleSignOut = useSignOut();
  if (caller === undefined || caller.user_name === null) {
    return undefined;
  }

  return (
    <Menu>
      <MenuTrigger
        className={buttonStyles("ghost", "w-(--size-control) px-0")}
        title="Account"
        aria-label="Account"
      >
        <UserRoundIcon />
      </MenuTrigger>
      {/* A fixed width makes a long user name wrap instead of widening the menu. */}
      <MenuPopup side="bottom" align="end" className="w-40">
        <div className="flex flex-col px-sm py-xs">
          <span className="text-body-md font-medium text-ink wrap-anywhere">
            {caller.user_name}
          </span>
          <span className="text-body-sm text-ink-muted">{ROLE_WORDS[caller.role]}</span>
        </div>
        <MenuSeparator />
        <MenuItem onClick={() => void handleSignOut()}>Sign out</MenuItem>
      </MenuPopup>
    </Menu>
  );
}
