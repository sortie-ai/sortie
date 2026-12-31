import { useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";

import { useAccess } from "@/api/access";
import { checkAccess } from "@/api/queries";
import { LiveProvider, startLiveStream, stopLiveStream } from "@/app/live";
import { FirstStartScreen } from "@/screens/access/FirstStartScreen";
import { SignInScreen } from "@/screens/access/SignInScreen";

import type { ReactNode } from "react";

interface AccessGateProps {
  children: ReactNode;
}

/** Draws the screen for the access of the tab, and `children` only for a caller who is served. */
export function AccessGate({ children }: AccessGateProps) {
  const access = useAccess();
  const client = useQueryClient();
  const { kind } = access;

  // An effect runs after the shell has left the tree, so no mounted query refills the cleared cache.
  useEffect(() => {
    if (kind === "checking") {
      // A refusal or a silent server has moved the tab by the time this rejects.
      checkAccess().catch(() => undefined);
    } else if (kind === "dashboard") {
      startLiveStream();
    } else {
      stopLiveStream();
      client.clear();
    }
  }, [kind, client]);

  switch (access.kind) {
    case "checking":
      return null;
    case "dashboard":
      return <LiveProvider>{children}</LiveProvider>;
    case "sign-in":
      return <SignInScreen access={access} />;
    case "first-start":
    case "unlisted-host":
      return <FirstStartScreen access={access} />;
  }
}
