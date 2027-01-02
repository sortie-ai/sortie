import { useId, useRef, useState } from "react";
import { flushSync } from "react-dom";

import { CommandCard } from "@/components/CommandCard";
import { Parts } from "@/components/Parts";
import { Button } from "@/components/ui/button";
import { Dialog, DialogPopup, DialogTitle } from "@/components/ui/dialog";
import { Field, RadioCards } from "@/components/ui/field";
import { Select } from "@/components/ui/select";
import { sortFailure } from "@/lib/access-answers";
import { focusMain } from "@/lib/focus-main";
import { ROLES } from "@/lib/roles";

import type { Dispatch, ReactNode, Ref, SetStateAction, SubmitEvent } from "react";

/** The values of a form by field id, trimmed; `""` for nothing chosen. */
export type FormValues = Readonly<Record<string, string>>;

/** One control of a form; `value` is what it starts with. */
export type DialogField = { id: string; label: string; value: string } & (
  | { kind: "text" | "role" }
  | { kind: "select"; options: readonly { value: string; label: string }[] }
  | { kind: "date"; min: string; isShown: (values: FormValues) => boolean }
);

/** A new link or token, which its dialog shows once. */
export interface Secret {
  title: string;
  noun: "Link" | "Token";
  value: string;
  line: string;
}

/** What a task that took effect reports: the row it changed, and the secret it made. */
export interface Outcome {
  id: string;
  name: string;
  secret?: Secret;
}

/** What a form and a confirmation share. */
export interface Task {
  title: string;
  /** One line over the fields or the facts. */
  text?: string;
  button: string;
  /** Whether a failed request may still have made something. */
  isCreate?: boolean;
  run: (values: FormValues) => Promise<Outcome>;
  /** Called once the change is read and drawn; the outcome never holds the secret. */
  onDone?: (outcome: Outcome) => void;
}

/** A task that asks for values first. */
export interface FormTask extends Task {
  fields: readonly DialogField[];
  /** Words what is wrong by field id, beyond a missing role and a half-typed date. */
  validate?: (values: FormValues) => Readonly<Record<string, string>>;
}

/** A destructive task, confirmed in the danger tone. */
export interface ConfirmTask extends Task {
  facts?: readonly string[];
}

type OpenTask = FormTask & { facts?: readonly string[]; tone: "primary" | "danger" };

type View =
  | { kind: "asking"; errors: Readonly<Record<string, string>>; problem?: string }
  | { kind: "sending" }
  | { kind: "refused"; reason: string }
  | { kind: "secret"; secret: Secret; outcome: Outcome; read: Promise<void> };

interface Session {
  task: OpenTask;
  restoreFocus: () => void;
  values: FormValues;
  view: View;
  isOpen: boolean;
  /** Whether closing has to read the lists again. */
  isListStale: boolean;
}

const ASKING = { kind: "asking", errors: {} } satisfies View;

// A disconnected or hidden element has no box.
function isRendered(element: HTMLElement): boolean {
  return element.getClientRects().length > 0;
}

/** Remembers where `opener` stands now, and returns what puts the focus back once the rows have changed. */
function focusReturn(opener: HTMLElement): () => void {
  const rows = [...document.querySelectorAll<HTMLElement>("[data-row]")].map(
    (row) => row.dataset.row ?? "",
  );
  const at = rows.indexOf(opener.closest<HTMLElement>("[data-row]")?.dataset.row ?? "");
  const near = at < 0 ? [] : [...rows.slice(at), ...rows.slice(0, at).reverse()];
  return () => {
    const target = [
      opener,
      ...near.map((id) =>
        document.querySelector<HTMLElement>(`[data-row="${CSS.escape(id)}"] [data-row-menu]`),
      ),
      ...document.querySelectorAll<HTMLElement>("[data-primary-action]"),
    ].find((element) => element !== null && isRendered(element));
    if (target) {
      target.focus();
    } else {
      focusMain();
    }
  };
}

export interface PrimaryActionProps {
  label: string;
  onOpen: (opener: HTMLElement) => void;
}

/** The one button of a view that opens a dialog; the focus returns to it when the row that opened one is gone. */
export function PrimaryAction({ label, onOpen }: PrimaryActionProps) {
  return (
    <Button variant="primary" data-primary-action onClick={(event) => onOpen(event.currentTarget)}>
      {label}
    </Button>
  );
}

async function readAndDraw(readAgain: () => Promise<void>): Promise<void> {
  await readAgain();
  // TanStack Query hands new data to its observers on a timer, which is queued before this one.
  await new Promise((resolve) => setTimeout(resolve, 0));
}

function ErrorText({ children }: { children: string }) {
  return (
    <p
      role="alert"
      className="rounded-xl border border-error-border bg-error-container p-md text-body-md text-ink"
    >
      {children}
    </p>
  );
}

function SecretResult({ secret }: { secret: Secret }) {
  const [hasCopyFailed, setHasCopyFailed] = useState(false);
  const noun = secret.noun.toLowerCase();

  return (
    <>
      <CommandCard
        label={secret.noun}
        text={secret.value}
        action={`Copy ${noun}`}
        isWrapping
        onCopy={(hasCopied) => setHasCopyFailed(!hasCopied)}
      />
      <div role="status">
        <p className="text-body-md text-ink-body">
          {hasCopyFailed
            ? `Could not copy. The ${noun} is selected, press Ctrl+C or Cmd+C.`
            : secret.line}
        </p>
      </div>
    </>
  );
}

interface FieldControlProps {
  field: DialogField;
  value: string;
  error: string | undefined;
  onValueChange: (value: string) => void;
  inputRef: Ref<HTMLInputElement>;
}

function FieldControl({ field, inputRef, ...control }: FieldControlProps) {
  switch (field.kind) {
    case "role":
      return <RadioCards label={field.label} options={ROLES} {...control} />;
    case "select":
      return <Select isField label={field.label} options={field.options} {...control} />;
    default:
      return (
        <Field
          label={field.label}
          kind={field.kind}
          min={field.kind === "date" ? field.min : undefined}
          ref={inputRef}
          {...control}
        />
      );
  }
}

interface TaskDialogProps {
  session: Session | undefined;
  onSessionChange: Dispatch<SetStateAction<Session | undefined>>;
  readAgain: () => Promise<void>;
}

function TaskDialog({ session, onSessionChange, readAgain }: TaskDialogProps) {
  const bodyId = useId();
  const bodyRef = useRef<HTMLDivElement>(null);
  const cancelRef = useRef<HTMLButtonElement>(null);
  const actionRef = useRef<HTMLButtonElement>(null);
  const dateInputs = useRef(new Map<string, HTMLInputElement>());

  const update = (change: Partial<Session>) => {
    onSessionChange((current) => current && { ...current, ...change });
  };

  // Draws the next state at once, so that what it adds can take the focus.
  const show = (change: Partial<Session>, focusTarget: () => HTMLElement | null | undefined) => {
    flushSync(() => update(change));
    focusTarget()?.focus();
  };

  const firstWrong = () => bodyRef.current?.querySelector<HTMLElement>("[aria-invalid='true']");

  const close = (read?: Promise<void>) => {
    update({ isOpen: false });
    // A row can go away with the read and take the focus with it.
    void read?.then(() => {
      if (document.activeElement === document.body) {
        session?.restoreFocus();
      }
    });
  };

  const dismiss = () => close(session?.isListStale ? readAndDraw(readAgain) : undefined);

  const fieldErrors = (fields: readonly DialogField[], values: FormValues) => {
    const errors: Record<string, string> = {};
    for (const field of fields) {
      if (field.kind === "role" && values[field.id] === "") {
        errors[field.id] = "Choose a role.";
      }
      // A half-typed date reads as empty, so only the control can tell it from no date.
      if (
        field.kind === "date" &&
        field.isShown(values) &&
        dateInputs.current.get(field.id)?.validity.badInput
      ) {
        errors[field.id] = "Enter a day, month and year.";
      }
    }
    return errors;
  };

  const showFailure = (error: unknown, { task, isListStale }: Session) => {
    const failure = sortFailure(error, task.isCreate ?? false);
    const stale = isListStale || task.isCreate || failure.kind === "refused";
    switch (failure.kind) {
      case "silent":
        update({ view: ASKING });
        break;
      case "field":
        show(
          {
            view: { kind: "asking", errors: { [failure.field]: failure.text } },
            isListStale: stale,
          },
          firstWrong,
        );
        break;
      case "refused":
        show(
          { view: { kind: "refused", reason: failure.text }, isListStale: stale },
          () => cancelRef.current,
        );
        break;
      case "failed":
        show(
          { view: { ...ASKING, problem: failure.text }, isListStale: stale },
          () => actionRef.current,
        );
        bodyRef.current?.scrollTo(0, bodyRef.current.scrollHeight);
        break;
    }
  };

  const handleSubmit = async (event: SubmitEvent) => {
    event.preventDefault();
    if (session?.view.kind !== "asking") {
      return;
    }
    const { task } = session;
    const values = Object.fromEntries(
      Object.entries(session.values).map(([id, value]) => [id, value.trim()]),
    );
    const errors = { ...task.validate?.(values), ...fieldErrors(task.fields, values) };
    if (Object.keys(errors).length > 0) {
      show({ view: { kind: "asking", errors } }, firstWrong);
      return;
    }
    update({ view: { kind: "sending" } });
    let answer: Outcome;
    try {
      answer = await task.run(values);
    } catch (error) {
      showFailure(error, session);
      return;
    }
    const { secret, ...outcome } = answer;
    const read = readAndDraw(readAgain);
    if (secret !== undefined) {
      show({ view: { kind: "secret", secret, outcome, read } }, () =>
        bodyRef.current?.querySelector("button"),
      );
      return;
    }
    await read;
    close();
    task.onDone?.(outcome);
  };

  const content = () => {
    if (session === undefined) {
      return undefined;
    }
    const { task, values, view } = session;
    const isSending = view.kind === "sending";
    const errors = view.kind === "asking" ? view.errors : {};

    let body: ReactNode;
    let buttons: ReactNode;
    if (view.kind === "secret") {
      body = <SecretResult secret={view.secret} />;
      buttons = (
        <Button
          variant="primary"
          onClick={() => {
            close(view.read);
            void view.read.then(() => task.onDone?.(view.outcome));
          }}
        >
          Done
        </Button>
      );
    } else {
      body =
        view.kind === "refused" ? (
          <ErrorText>{view.reason}</ErrorText>
        ) : (
          <>
            {task.text === undefined ? undefined : (
              <p className="text-body-md text-ink-body">{task.text}</p>
            )}
            {task.facts === undefined ? undefined : (
              <Parts parts={task.facts} className="text-body-sm text-ink-muted" />
            )}
            {task.fields
              .filter((field) => field.kind !== "date" || field.isShown(values))
              .map((field) => (
                <FieldControl
                  key={field.id}
                  field={field}
                  value={values[field.id] ?? ""}
                  error={errors[field.id]}
                  onValueChange={(value) => update({ values: { ...values, [field.id]: value } })}
                  inputRef={(input) => {
                    if (input !== null) {
                      dateInputs.current.set(field.id, input);
                    }
                  }}
                />
              ))}
            {view.kind === "asking" && view.problem !== undefined ? (
              <ErrorText>{view.problem}</ErrorText>
            ) : undefined}
          </>
        );
      // A disabled button that cannot keep the focus lets it fall out of the dialog.
      buttons = (
        <>
          <Button ref={cancelRef} disabled={isSending} focusableWhenDisabled onClick={dismiss}>
            {view.kind === "refused" ? "Close" : "Cancel"}
          </Button>
          {view.kind === "refused" ? undefined : (
            <Button
              ref={actionRef}
              type="submit"
              variant={task.tone}
              disabled={isSending}
              focusableWhenDisabled
            >
              {task.button}
            </Button>
          )}
        </>
      );
    }

    return (
      <DialogPopup
        isTask
        aria-describedby={bodyId}
        aria-busy={isSending || undefined}
        initialFocus={() =>
          bodyRef.current?.querySelector<HTMLElement>(
            ':is(input, button, [role="radio"]):not([tabindex="-1"])',
          ) ?? cancelRef.current
        }
        finalFocus={false}
      >
        <form
          noValidate
          onSubmit={(event) => void handleSubmit(event)}
          className="flex min-h-0 flex-col"
        >
          <DialogTitle className="px-lg pt-lg font-heading wrap-anywhere">
            {view.kind === "secret" ? view.secret.title : task.title}
          </DialogTitle>
          <div
            id={bodyId}
            ref={bodyRef}
            className="flex min-h-0 flex-col gap-md overflow-y-auto px-lg pt-sm pb-lg"
          >
            {body}
          </div>
          <div className="flex justify-end gap-xs px-lg pb-lg">{buttons}</div>
        </form>
      </DialogPopup>
    );
  };

  return (
    <Dialog
      open={session?.isOpen ?? false}
      onOpenChange={(_, details) => {
        if (session?.view.kind === "sending" || session?.view.kind === "secret") {
          details.cancel();
          return;
        }
        dismiss();
      }}
      onOpenChangeComplete={(isOpen) => {
        if (!isOpen) {
          session?.restoreFocus();
          onSessionChange(undefined);
        }
      }}
    >
      {content()}
    </Dialog>
  );
}

/**
 * The one dialog behind every action of a screen: a form or a confirmation, its refusal or failure,
 * and the single showing of a new secret. The screen renders `dialog` and hands each opening the
 * control that caused it; `readAgain` reads the lists the screen shows.
 */
export function useTaskDialog(readAgain: () => Promise<void>): {
  dialog: ReactNode;
  openForm: (task: FormTask, opener: HTMLElement) => void;
  openConfirm: (task: ConfirmTask, opener: HTMLElement) => void;
} {
  const [session, setSession] = useState<Session>();

  const open = (task: OpenTask, opener: HTMLElement) => {
    setSession({
      task,
      restoreFocus: focusReturn(opener),
      values: Object.fromEntries(task.fields.map((field) => [field.id, field.value])),
      view: ASKING,
      isOpen: true,
      isListStale: false,
    });
  };

  return {
    dialog: <TaskDialog session={session} onSessionChange={setSession} readAgain={readAgain} />,
    openForm: (task, opener) => open({ ...task, tone: "primary" }, opener),
    openConfirm: (task, opener) => open({ ...task, fields: [], tone: "danger" }, opener),
  };
}
