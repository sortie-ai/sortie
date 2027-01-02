import { useId } from "react";

import { ChevronDownIcon } from "@/components/icons";
import { FieldLabel, FieldMessage } from "@/components/ui/field";
import { Menu, MenuPopup, MenuRadioGroup, MenuRadioItem, MenuTrigger } from "@/components/ui/menu";
import { SELECT_TRIGGER } from "@/components/ui/select-trigger";
import { cn } from "@/lib/cn";

import type { Ref } from "react";

export interface SelectProps {
  /** The word before the value of a filter, or the label over a form field. It names the menu too. */
  label: string;
  value: string;
  options: readonly { value: string; label: string }[];
  /** Fires on every choice, that of the chosen option included. */
  onValueChange: (value: string) => void;
  /** Draws a full-width form field under its label instead of a filter. */
  isField?: boolean;
  /** What is wrong with a form field. */
  error?: string | undefined;
  ref?: Ref<HTMLButtonElement>;
}

export function Select({
  label,
  value,
  options,
  onValueChange,
  isField = false,
  error,
  ref,
}: SelectProps) {
  const id = useId();
  const labelId = `${id}-label`;
  const valueId = `${id}-value`;
  const messageId = `${id}-message`;
  const valueText = options.find((option) => option.value === value)?.label;

  const menu = (
    <Menu>
      <MenuTrigger
        ref={ref}
        id={id}
        className={cn(SELECT_TRIGGER, isField && "w-full justify-between")}
        aria-labelledby={isField ? `${labelId} ${valueId}` : undefined}
        aria-invalid={error === undefined ? undefined : true}
        aria-describedby={error === undefined ? undefined : messageId}
      >
        {isField ? undefined : label}
        <span id={valueId} className={cn("text-ink", isField && "truncate font-normal")}>
          {valueText}
        </span>
        <ChevronDownIcon className={isField ? "text-ink-muted" : undefined} />
      </MenuTrigger>
      <MenuPopup aria-label={label}>
        <MenuRadioGroup value={value}>
          {options.map((option) => (
            <MenuRadioItem
              key={option.value}
              value={option.value}
              onClick={() => onValueChange(option.value)}
              closeOnClick
            >
              {option.label}
            </MenuRadioItem>
          ))}
        </MenuRadioGroup>
      </MenuPopup>
    </Menu>
  );

  if (!isField) {
    return menu;
  }
  return (
    <div className="flex flex-col gap-xxs">
      <FieldLabel id={labelId} onClick={() => document.getElementById(id)?.focus()}>
        {label}
      </FieldLabel>
      {menu}
      <FieldMessage id={messageId}>{error}</FieldMessage>
    </div>
  );
}
