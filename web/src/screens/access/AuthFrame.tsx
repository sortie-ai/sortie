import { useEffect, useRef, useState } from "react";

import { ApiError } from "@/api/client";
import { BrandMark } from "@/app/BrandMark";
import { useScreenDocument } from "@/app/document-status";
import { Code } from "@/components/Code";
import { CommandCard } from "@/components/CommandCard";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { setupAddress } from "@/lib/setup-address";

import type { ReactNode, SubmitEvent } from "react";

export const UNAVAILABLE_TEXT =
  "Sortie could not read its accounts. Try again. If this goes on, look in the Sortie log.";
export const INSECURE_TEXT =
  "Sortie accepts a password only over a secure connection. Open it at an address that starts with https://, or at localhost on the server.";

export const LINK_STYLES =
  "text-link underline underline-offset-2 hover:text-link-hover focus-visible:outline-2 focus-visible:outline-offset-0 focus-visible:outline-focus-ring active:text-link-active";

const INPUT_STYLES =
  "h-(--size-control) w-full min-w-0 rounded-lg border border-line bg-field px-sm text-body-md text-ink transition-colors duration-(--duration-feedback) not-read-only:hover:border-line-medium read-only:bg-transparent focus-visible:outline-2 focus-visible:-outline-offset-1 focus-visible:outline-focus-ring aria-invalid:border-line-error aria-invalid:outline-line-error";

/** Returns what a form says about an answer that every form words alike. */
export function problemText(error: unknown): string {
  if (!(error instanceof ApiError) || error.code === null) {
    return "Sortie did not answer. Try again.";
  }
  switch (error.code) {
    case "insecure_transport":
      return INSECURE_TEXT;
    case "sign_in_busy":
      return "Too many sign-ins at once. Try again in a few seconds.";
    case "authentication_unavailable":
      return UNAVAILABLE_TEXT;
    default:
      return error.serverMessage ?? error.message;
  }
}

/** Returns what is wrong with a password about to be set, counted as the server counts it. */
export function newPasswordError(password: string): string | undefined {
  if (password === "") {
    return "Enter a password.";
  }
  const length = Array.from(password.normalize("NFC")).length;
  return length < 15 || length > 256 ? "A password has 15 to 256 characters." : undefined;
}

interface AuthFrameProps {
  title: string;
  documentTitle: string;
  isWide?: boolean;
  children: ReactNode;
}

/** The page of a screen outside the shell: the mark over one card. */
export function AuthFrame({ title, documentTitle, isWide = false, children }: AuthFrameProps) {
  useScreenDocument(documentTitle);

  return (
    <main
      id="main"
      data-ground="surface"
      className="flex min-h-screen flex-col items-center px-md pt-[12vh] pb-xl"
    >
      <div
        className={cn(
          "flex w-full flex-col gap-lg",
          isWide ? "max-w-(--container-md)" : "max-w-(--container-sm)",
        )}
      >
        <div className="flex items-center justify-center gap-sm">
          <BrandMark />
          <span className="font-heading text-h7 font-semibold">Sortie</span>
        </div>
        <div className="flex max-w-full flex-col gap-lg overflow-clip rounded-xl border border-line bg-canvas p-lg">
          <h1 className="font-heading text-h6 font-semibold text-ink">{title}</h1>
          {children}
        </div>
      </div>
    </main>
  );
}

export function AuthText({ children }: { children: ReactNode }) {
  return <p className="text-body-md text-ink-body">{children}</p>;
}

export function ErrorBox({ children }: { children: ReactNode }) {
  return (
    <p
      role="alert"
      className="rounded-xl border border-error-border bg-error-container p-md text-body-md text-ink"
    >
      {children}
    </p>
  );
}

/** Where focus goes after an answer: a field at fault, else `field`, else the button. */
export interface FormAnswer {
  field?: "password";
}

interface AuthFormProps {
  submitLabel: string;
  isBusy: boolean;
  /** A new object after each press that was checked or answered. */
  answer: FormAnswer | undefined;
  onSubmit: () => void;
  children: ReactNode;
}

export function AuthForm({ submitLabel, isBusy, answer, onSubmit, children }: AuthFormProps) {
  const formRef = useRef<HTMLFormElement>(null);

  useEffect(() => {
    const form = formRef.current;
    if (form === null || answer === undefined) {
      return;
    }
    const target =
      form.querySelector<HTMLElement>("[aria-invalid='true']") ??
      form.querySelector<HTMLElement>(
        answer.field === undefined ? "[type='submit']" : `#${answer.field}`,
      );
    target?.focus();
  }, [answer]);

  const handleSubmit = (event: SubmitEvent) => {
    event.preventDefault();
    if (!isBusy) {
      onSubmit();
    }
  };

  return (
    <form ref={formRef} noValidate className="flex flex-col gap-md" onSubmit={handleSubmit}>
      {children}
      <Button type="submit" variant="primary" disabled={isBusy} className="mt-xs w-full">
        {submitLabel}
      </Button>
    </form>
  );
}

interface AuthFieldProps {
  id: "name" | "password";
  label: string;
  autoComplete: "username" | "current-password" | "new-password";
  value: string;
  onChange?: (value: string) => void;
  error?: string | undefined;
  hint?: string;
  isReadOnly?: boolean;
  maxLength?: number | undefined;
  hasAutoFocus?: boolean;
}

export function AuthField({
  id,
  label,
  autoComplete,
  value,
  onChange,
  error,
  hint,
  isReadOnly = false,
  maxLength,
  hasAutoFocus = false,
}: AuthFieldProps) {
  const [isRevealed, setIsRevealed] = useState(false);
  const isPassword = id === "password";
  const note = error ?? hint;

  const input = (
    <input
      id={id}
      name={id}
      type={isPassword && !isRevealed ? "password" : "text"}
      autoComplete={autoComplete}
      autoCapitalize="none"
      spellCheck={false}
      autoFocus={hasAutoFocus}
      readOnly={isReadOnly}
      required={!isReadOnly}
      maxLength={maxLength}
      value={value}
      onChange={(event) => onChange?.(event.target.value)}
      aria-invalid={error === undefined ? undefined : true}
      aria-describedby={note === undefined ? undefined : `${id}-note`}
      className={cn(INPUT_STYLES, isPassword && "pr-xxxl")}
    />
  );

  return (
    <div className="flex flex-col gap-xxs">
      <label htmlFor={id} className="cursor-pointer text-body-md font-medium text-ink">
        {label}
      </label>
      {isPassword ? (
        <div className="relative flex items-center">
          {input}
          <Button
            variant="ghost"
            className="absolute right-xxs h-lg! px-xs!"
            onClick={() => setIsRevealed(!isRevealed)}
          >
            {isRevealed ? "Hide" : "Show"}
          </Button>
        </div>
      ) : (
        input
      )}
      {note !== undefined && (
        <p
          id={`${id}-note`}
          className={cn("text-body-sm", error === undefined ? "text-ink-muted" : "text-error")}
        >
          {note}
        </p>
      )}
    </div>
  );
}

export function SetupCommandCard() {
  return (
    <CommandCard
      label="Terminal on the server"
      text="sortie admin setup-link"
      action="Copy command"
    />
  );
}

export function SetupAddressCard() {
  return <CommandCard label="Setup address" text={setupAddress()} action="Copy address" />;
}

/** The part of a sentence that says where the setup token lies when no command reaches Sortie. */
export function SetupFileSteps() {
  return (
    <>
      open the <Code>.setup-token</Code> file in the <Code>.sortie</Code> folder next to the Sortie
      database. Add the token from it to the end of this address and open it
    </>
  );
}
