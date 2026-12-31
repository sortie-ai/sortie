import { useState } from "react";

import { useStateQuery } from "@/api/queries";
import { Code } from "@/components/Code";
import { CommandCard } from "@/components/CommandCard";
import { TriangleAlertIcon, XIcon } from "@/components/icons";
import { cn } from "@/lib/cn";
import { dismissExposure, useIsExposureDismissed } from "@/lib/exposure-dismissal";
import { setupAddress } from "@/lib/setup-address";

import type { StateResponse } from "@/api/types.gen";
import type { ReactNode } from "react";

type SignInRemedy = NonNullable<StateResponse["sign_in_remedy"]>;

function commandCard(command: string): ReactNode {
  return <CommandCard label="Terminal on the server" text={command} action="Copy command" />;
}

function signInRemedy(remedy: SignInRemedy): { text: ReactNode; card: ReactNode } {
  switch (remedy) {
    case "setup_link":
      return {
        text: "To turn on sign-in, run this command on the server and open the link it prints.",
        card: commandCard("sortie admin setup-link"),
      };
    case "auth_on":
      return {
        text: "To turn on sign-in, run this command on the server.",
        card: commandCard("sortie admin auth on"),
      };
    case "setup_file":
      return {
        text: (
          <>
            To turn on sign-in, on the server open the <Code>.setup-token</Code> file in the{" "}
            <Code>.sortie</Code> folder next to the Sortie database. Add the token from it to the
            end of this address and open it.
          </>
        ),
        card: <CommandCard label="Setup address" text={setupAddress()} action="Copy address" />,
      };
    case "stopped_setup_link":
      return {
        text: "To turn on sign-in, stop Sortie and run this command on the server. Then start Sortie and open the link the command printed.",
        card: commandCard("sortie admin setup-link"),
      };
    case "stopped_auth_on":
      return {
        text: "To turn on sign-in, stop Sortie, run this command on the server and start Sortie again.",
        card: commandCard("sortie admin auth on"),
      };
  }
}

function allowedHostsLines(hosts: readonly string[]): string {
  return ["server:", "  allowed_hosts:", ...hosts.map((host) => `    - ${host}`)].join("\n");
}

interface RemedyProps {
  text: ReactNode;
  card: ReactNode;
  isNarrow: boolean;
}

function Remedy({ text, card, isNarrow }: RemedyProps) {
  return (
    <div className="flex min-w-0 flex-col gap-xs">
      <p>{text}</p>
      <div className={cn(isNarrow && "max-w-(--container-xl)")}>{card}</div>
    </div>
  );
}

interface BannerCardProps {
  remedy: SignInRemedy;
  hosts: readonly string[];
}

function BannerCard({ remedy, hosts }: BannerCardProps) {
  const [isOpen, setIsOpen] = useState(false);
  const hasHosts = hosts.length > 0;
  const signIn = signInRemedy(remedy);

  return (
    <div
      role="status"
      className="mb-xxl flex items-start gap-sm rounded-xl border border-warning-border bg-warning-container p-md text-body-md text-ink"
    >
      <span className="flex h-lh shrink-0 items-center">
        <TriangleAlertIcon className="text-warning" />
      </span>
      <div className="flex min-w-0 flex-1 flex-col gap-sm">
        <div className="flex items-start justify-between gap-md">
          <strong className="text-body-md font-bold text-warning">
            Anyone who can reach this address can use Sortie without signing in.
          </strong>
          <button
            type="button"
            aria-expanded={isOpen}
            aria-controls="exposure-remedies"
            onClick={() => setIsOpen(!isOpen)}
            className="ml-auto shrink-0 cursor-pointer whitespace-nowrap text-ink underline underline-offset-2 hover:text-link-hover focus-visible:outline-2 focus-visible:outline-offset-0 focus-visible:outline-focus-ring active:text-link-active"
          >
            {isOpen ? "Hide" : "How to fix"}
          </button>
          <button
            type="button"
            title="Dismiss"
            aria-label="Dismiss"
            onClick={() => dismissExposure(hosts)}
            className="-my-0.5 inline-flex size-lg shrink-0 cursor-pointer items-center justify-center rounded-lg bg-transparent text-ink-body transition-colors duration-(--duration-feedback) select-none hover:bg-state-hover hover:text-ink focus-visible:-outline-offset-1 focus-visible:outline-2 focus-visible:outline-focus-ring active:bg-state-pressed"
          >
            <XIcon />
          </button>
        </div>
        <div
          id="exposure-remedies"
          hidden={!isOpen}
          className={cn("grid gap-md", hasHosts && "lg:grid-cols-2")}
        >
          <Remedy text={signIn.text} card={signIn.card} isNarrow={!hasHosts} />
          {hasHosts ? (
            <Remedy
              text="To stop answering under any other host name, add these lines to the Sortie configuration and restart it. Leave out any name you do not know."
              card={
                <CommandCard
                  label="Sortie configuration"
                  text={allowedHostsLines(hosts)}
                  action="Copy lines"
                />
              }
              isNarrow={false}
            />
          ) : undefined}
        </div>
      </div>
    </div>
  );
}

/** Warns, until dismissed, that anybody who reaches the dashboard can use it. */
export function ExposureBanner() {
  const { data } = useStateQuery();
  const hosts = data?.exposure?.unlisted_hosts ?? [];
  const isDismissed = useIsExposureDismissed(hosts);
  if (!data?.exposure || data.sign_in_remedy === null || isDismissed) {
    return undefined;
  }
  return <BannerCard remedy={data.sign_in_remedy} hosts={hosts} />;
}
