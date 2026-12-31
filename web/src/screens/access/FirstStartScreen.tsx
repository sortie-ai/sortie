import { CommandCard } from "@/components/CommandCard";

import {
  AuthFrame,
  AuthText,
  SetupAddressCard,
  SetupCommandCard,
  SetupFileSteps,
} from "./AuthFrame";

import type { Access } from "@/api/access";
import type { ReactNode } from "react";

const DOCUMENT_TITLE = "Set up Sortie";

interface WaySectionProps {
  title: string;
  text: ReactNode;
  children: ReactNode;
}

function WaySection({ title, text, children }: WaySectionProps) {
  return (
    <section className="flex flex-col gap-xs">
      <h2 className="text-body-md font-bold text-ink">{title}</h2>
      <AuthText>{text}</AuthText>
      {children}
    </section>
  );
}

interface FirstStartScreenProps {
  access: Extract<Access, { kind: "first-start" | "unlisted-host" }>;
}

/** Tells a person how to set up a new installation, or how to allow the address they opened. */
export function FirstStartScreen({ access }: FirstStartScreenProps) {
  if (access.kind === "unlisted-host") {
    const { hostname } = window.location;
    return (
      <AuthFrame title="This address is not allowed yet" documentTitle={DOCUMENT_TITLE} isWide>
        <AuthText>
          You opened Sortie at <strong className="font-bold text-ink">{hostname}</strong>, which is
          not on its list of allowed host names. To allow it, add these lines to the Sortie
          configuration on the server and restart Sortie.
        </AuthText>
        <CommandCard
          label="Sortie configuration"
          text={`server:\n  allowed_hosts:\n    - ${hostname}`}
          action="Copy lines"
        />
      </AuthFrame>
    );
  }

  return (
    <AuthFrame title="Sortie is not set up yet" documentTitle={DOCUMENT_TITLE} isWide>
      <AuthText>
        Choose how people get in. Both ways need access to the server where Sortie runs. If you do
        not have it, ask the person who runs it.
      </AuthText>
      {access.setup === "file" ? (
        <WaySection
          title="With sign-in"
          text={
            <>
              On the server, <SetupFileSteps />. There you create the first administrator.
            </>
          }
        >
          <SetupAddressCard />
        </WaySection>
      ) : (
        <WaySection
          title="With sign-in"
          text="Run this command on the server, then open the link it prints to create the first administrator."
        >
          <SetupCommandCard />
        </WaySection>
      )}
      <div role="separator" className="h-px bg-line" />
      <WaySection
        title="Without sign-in"
        text="Add these lines to the Sortie configuration and restart Sortie. Anyone who can reach this address can then use it."
      >
        <CommandCard
          label="Sortie configuration"
          text={"server:\n  trust_network: true"}
          action="Copy lines"
        />
      </WaySection>
    </AuthFrame>
  );
}
