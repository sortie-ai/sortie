/** Moves the focus to the content of the page, for when the control that held it is gone. */
export function focusMain(): void {
  const main = document.getElementById("main");
  if (main !== null) {
    // Focusable only from here on: a `<main>` that always is one takes the focus on any click in it.
    main.tabIndex = -1;
    main.classList.add("outline-none");
    main.focus();
  }
}
