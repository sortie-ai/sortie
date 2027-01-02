import { createContext, useContext, useRef } from "react";

import { Menu as BaseMenu } from "@base-ui/react/menu";

import { CheckIcon } from "@/components/icons";
import { cn } from "@/lib/cn";

import type { BaseUIEvent } from "@base-ui/react/types";
import type { FocusEvent, KeyboardEvent, MouseEvent, ReactNode, RefObject } from "react";

/** True from a press on the trigger until the menu it opened first takes the focus. */
const PressOpenRefContext = createContext<RefObject<boolean>>({
  current: false,
});

export interface MenuProps {
  children: ReactNode;
}

export function Menu({ children }: MenuProps) {
  const isPressOpenRef = useRef(false);
  return (
    <PressOpenRefContext value={isPressOpenRef}>
      {/* A hover only paints, so the focus and what Enter runs stay where they are. */}
      <BaseMenu.Root
        highlightItemOnHover={false}
        onOpenChange={(open, details) => {
          isPressOpenRef.current = open && details.reason === "trigger-press";
        }}
      >
        {children}
      </BaseMenu.Root>
    </PressOpenRefContext>
  );
}

export type MenuTriggerProps = BaseMenu.Trigger.Props;

export function MenuTrigger(props: MenuTriggerProps) {
  return <BaseMenu.Trigger {...props} />;
}

export interface MenuPopupProps {
  /** Names the menu in place of its trigger's text. */
  "aria-label"?: string;
  children: ReactNode;
  side?: BaseMenu.Positioner.Props["side"];
  align?: BaseMenu.Positioner.Props["align"];
  className?: string;
}

/** Renders above the page, outside any dark ancestor such as the rail. */
export function MenuPopup({
  children,
  side = "bottom",
  align = "start",
  className,
  ...rest
}: MenuPopupProps) {
  const isPressOpenRef = useContext(PressOpenRefContext);

  // A press leaves Base UI's focus on the popup (pointer) or the first item (Enter, Space).
  function handleFocus(event: FocusEvent<HTMLDivElement>) {
    if (!isPressOpenRef.current) {
      return;
    }
    isPressOpenRef.current = false;
    const popup = event.currentTarget;
    const item =
      popup.querySelector<HTMLElement>('[aria-checked="true"]') ??
      popup.querySelector<HTMLElement>('[role^="menuitem"]');
    item?.focus({ preventScroll: true });
  }

  // Base UI stops Shift+Tab on the button; the browser has to go on from there.
  function handleKeyDown(event: BaseUIEvent<KeyboardEvent<HTMLDivElement>>) {
    if (event.key === "Tab" && event.shiftKey) {
      event.preventBaseUIHandler();
      document.querySelector<HTMLElement>(`[aria-controls="${event.currentTarget.id}"]`)?.focus();
    }
  }

  return (
    <BaseMenu.Portal>
      <BaseMenu.Positioner
        side={side}
        align={align}
        sideOffset={4}
        className="z-(--z-menu) outline-hidden"
      >
        <BaseMenu.Popup
          className={cn(
            "max-h-(--container-xs) min-w-[max(--spacing(40),var(--anchor-width))] overflow-y-auto origin-(--transform-origin) rounded-lg border border-line bg-canvas py-xxs text-ink shadow-lg outline-hidden",
            "transition-[opacity,translate] duration-(--duration-enter-small) ease-enter",
            "data-ending-style:duration-(--duration-exit) data-ending-style:ease-exit",
            "data-starting-style:opacity-0 data-ending-style:opacity-0",
            "data-[side=top]:data-starting-style:translate-y-(--offset-anchored) data-[side=top]:data-ending-style:translate-y-(--offset-anchored)",
            "data-[side=bottom]:data-starting-style:-translate-y-(--offset-anchored) data-[side=bottom]:data-ending-style:-translate-y-(--offset-anchored)",
            className,
          )}
          onFocus={handleFocus}
          onKeyDown={handleKeyDown}
          {...rest}
        >
          {children}
        </BaseMenu.Popup>
      </BaseMenu.Positioner>
    </BaseMenu.Portal>
  );
}

export interface MenuRadioGroupProps<Value extends string> {
  value: Value;
  onValueChange?: (value: Value) => void;
  children: ReactNode;
}

export function MenuRadioGroup<Value extends string>({
  value,
  onValueChange,
  children,
}: MenuRadioGroupProps<Value>) {
  return (
    <BaseMenu.RadioGroup value={value} onValueChange={(next) => onValueChange?.(next as Value)}>
      {children}
    </BaseMenu.RadioGroup>
  );
}

// Keeps the press that opened a menu from running the item it is released over.
function handleItemMouseUp(event: BaseUIEvent<MouseEvent>) {
  event.preventBaseUIHandler();
}

export interface MenuRadioItemProps {
  value: string;
  /** Fires on every press, including one on the checked item, which the group reports no change for. */
  onClick?: () => void;
  closeOnClick?: boolean;
  children: ReactNode;
}

export function MenuRadioItem({ value, onClick, closeOnClick, children }: MenuRadioItemProps) {
  return (
    <BaseMenu.RadioItem
      value={value}
      onClick={onClick}
      closeOnClick={closeOnClick}
      onMouseUp={handleItemMouseUp}
      className="grid cursor-default grid-cols-[var(--size-icon)_1fr] items-center gap-xs px-sm py-xs text-body-md outline-hidden select-none hover:bg-item-hover focus-visible:bg-item-hover active:bg-item-selected"
    >
      <BaseMenu.RadioItemIndicator className="col-start-1 flex text-ink-muted">
        <CheckIcon />
      </BaseMenu.RadioItemIndicator>
      <span className="col-start-2 flex items-center gap-xs">{children}</span>
    </BaseMenu.RadioItem>
  );
}

export interface MenuItemProps {
  onClick: () => void;
  children: ReactNode;
}

export function MenuItem({ onClick, children }: MenuItemProps) {
  return (
    <BaseMenu.Item
      onClick={onClick}
      onMouseUp={handleItemMouseUp}
      className="flex cursor-default items-center px-sm py-xs text-body-md outline-hidden select-none hover:bg-item-hover focus-visible:bg-item-hover active:bg-item-selected"
    >
      {children}
    </BaseMenu.Item>
  );
}

export function MenuSeparator() {
  return <div role="separator" className="my-xxs h-px bg-line" />;
}
