import { Radio as BaseRadio } from "@base-ui/react/radio";
import { RadioGroup as BaseRadioGroup } from "@base-ui/react/radio-group";
import { useId } from "react";

import type { KeyboardEvent, Ref } from "react";

export interface FieldLabelProps {
  id?: string;
  htmlFor?: string;
  onClick?: () => void;
  children: string;
}

/** The label over a form control. */
export function FieldLabel({ children, ...rest }: FieldLabelProps) {
  return (
    <label className="cursor-pointer text-body-md font-medium text-ink" {...rest}>
      {children}
    </label>
  );
}

export interface FieldMessageProps {
  /** What the control's `aria-describedby` names. */
  id: string;
  /** What is wrong with the field; `undefined` draws nothing. */
  children: string | undefined;
}

/** The error under a form control. */
export function FieldMessage({ id, children }: FieldMessageProps) {
  return children === undefined ? undefined : (
    <p id={id} className="text-body-sm text-error">
      {children}
    </p>
  );
}

export interface FieldProps {
  label: string;
  kind: "text" | "date";
  value: string;
  onValueChange: (value: string) => void;
  error?: string | undefined;
  /** The first day a date field offers. */
  min?: string;
  ref?: Ref<HTMLInputElement>;
}

export function Field({ label, kind, value, onValueChange, error, min, ref }: FieldProps) {
  const id = useId();
  const messageId = `${id}-message`;

  return (
    <div className="flex flex-col gap-xxs">
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <input
        id={id}
        ref={ref}
        type={kind}
        min={min}
        value={value}
        onChange={(event) => onValueChange(event.target.value)}
        autoComplete="off"
        autoCapitalize="none"
        spellCheck={false}
        aria-invalid={error === undefined ? undefined : true}
        aria-describedby={error === undefined ? undefined : messageId}
        className="h-(--size-control) w-full min-w-0 rounded-lg border border-line bg-field px-sm text-body-md text-ink transition-colors duration-(--duration-feedback) hover:border-line-medium focus-visible:outline-2 focus-visible:-outline-offset-1 focus-visible:outline-focus-ring aria-invalid:border-line-error aria-invalid:outline-line-error"
      />
      <FieldMessage id={messageId}>{error}</FieldMessage>
    </div>
  );
}

// A native radio submits its form on Enter; Base UI's radio swallows the key.
function submitOnEnter(event: KeyboardEvent<HTMLElement>) {
  if (event.key === "Enter") {
    event.currentTarget.closest("form")?.requestSubmit();
  }
}

export interface RadioCardsProps {
  label: string;
  options: readonly { value: string; label: string; line: string }[];
  /** `""` for nothing chosen. */
  value: string;
  onValueChange: (value: string) => void;
  error?: string | undefined;
}

/** One choice among a few, each option with the line that explains it. */
export function RadioCards({ label, options, value, onValueChange, error }: RadioCardsProps) {
  const id = useId();
  const labelId = `${id}-label`;
  const messageId = `${id}-message`;
  // Only the radio that should take the focus is marked invalid, so a form can find it.
  const invalidValue = options.some((option) => option.value === value) ? value : options[0]?.value;

  return (
    <div className="flex flex-col gap-xxs">
      <span id={labelId} className="text-body-md font-medium text-ink">
        {label}
      </span>
      <BaseRadioGroup
        aria-labelledby={labelId}
        value={value}
        onValueChange={onValueChange}
        className="flex flex-col divide-y divide-line overflow-clip rounded-lg border border-line has-aria-invalid:border-line-error"
      >
        {options.map((option) => {
          const lineId = `${id}-${option.value}`;
          const isInvalid = error !== undefined && option.value === invalidValue;
          return (
            <label
              key={option.value}
              className="grid cursor-pointer grid-cols-[auto_minmax(0,1fr)] gap-x-sm px-sm py-xs transition-colors duration-(--duration-feedback) hover:bg-state-hover has-checked:bg-surface"
            >
              <BaseRadio.Root
                value={option.value}
                onKeyDown={submitOnEnter}
                aria-invalid={isInvalid ? true : undefined}
                aria-describedby={isInvalid ? `${lineId} ${messageId}` : lineId}
                className="my-0.5 size-4 shrink-0 cursor-pointer rounded-full border border-line-strong bg-field focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus-ring data-checked:border-[5px] data-checked:border-primary data-checked:bg-canvas"
              />
              <span className="text-body-md text-ink">{option.label}</span>
              <span id={lineId} className="col-start-2 text-body-sm text-ink-muted">
                {option.line}
              </span>
            </label>
          );
        })}
      </BaseRadioGroup>
      <FieldMessage id={messageId}>{error}</FieldMessage>
    </div>
  );
}
