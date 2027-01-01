/** Reports whether the host OS uses macOS shortcut modifiers (⌘/⌥). */
export function isMac(): boolean {
  if (typeof navigator === "undefined") return true;
  return /Mac|Darwin|iPhone|iPad/i.test(navigator.userAgent || navigator.platform || "");
}

/** The mail list's single keys, by what they do to the mail open. */
const ACTS: Record<string, string> = {
  e: "archive",
  "#": "delete",
  delete: "delete",
  u: "toggle_read",
  s: "toggle_star",
  b: "snooze",
};

/** The key pressed, in lower case: on a layout of another script (Cyrillic), the Latin letter there. */
function keyOf(e: KeyboardEvent): string {
  const letter = /^Key([A-Z])$/.exec(e.code)?.[1];
  const other = e.key.length === 1 && e.key.charCodeAt(0) > 0x7f;
  return (letter && other ? letter : e.key).toLowerCase();
}

/** Whether what has the focus in the page takes text or picks by letters. */
function takesText(e: KeyboardEvent): boolean {
  const el = e.target as Element | null;
  return !!el?.closest?.("input,textarea,select,[contenteditable]:not([contenteditable=false])");
}

/**
 * Forwards ⌘[/⌘] (Ctrl+[/] on Windows/Linux) to navigate(-1 / 1), and ⌘F/⌘K (Ctrl+F/K) to search,
 * ⌘S (Ctrl+S) to save, ⌘P (Ctrl+P) to print, ⌘B (Ctrl+B) to sidebar, and the list's single keys
 * (E, #, ⌦, U, S) to act, when given: native shortcuts miss keys while an embedded page has the
 * keyboard. A held key does the last two once. Not while an IME composes. Listens on win (default this window;
 * the reader also passes its body's iframe window). Returns the remover.
 */
export function forwardShortcuts(
  navigate: (dir: number) => Promise<unknown>,
  win: Window = window,
  search?: () => Promise<unknown>,
  save?: () => Promise<unknown>,
  print?: () => Promise<unknown>,
  sidebar?: () => Promise<unknown>,
  act?: (act: string) => Promise<unknown>,
): () => void {
  const on = (e: KeyboardEvent) => {
    if (act && !e.metaKey && !e.ctrlKey && !e.altKey && !e.isComposing) {
      const key = keyOf(e);
      if (!(key in ACTS) || e.shiftKey !== (key === "#") || takesText(e)) return;
      e.preventDefault();
      if (!e.repeat) act(ACTS[key]).catch(() => {});
      return;
    }
    const primary = isMac() ? e.metaKey && !e.ctrlKey : e.ctrlKey !== e.metaKey;
    if (!primary || e.altKey || e.shiftKey || e.isComposing) return;
    if (search && (e.key.toLowerCase() === "f" || e.key.toLowerCase() === "k")) {
      e.preventDefault();
      search().catch(() => {});
      return;
    }
    if (save && e.key.toLowerCase() === "s") {
      e.preventDefault();
      save().catch(() => {});
      return;
    }
    if (print && e.key.toLowerCase() === "p") {
      e.preventDefault();
      print().catch(() => {});
      return;
    }
    if (sidebar && keyOf(e) === "b") {
      e.preventDefault();
      if (!e.repeat) sidebar().catch(() => {});
      return;
    }
    const dir = e.key === "[" ? -1 : e.key === "]" ? 1 : 0;
    if (!dir) return;
    e.preventDefault();
    navigate(dir).catch(() => {}); // a refused navigation leaves the page as it is
  };
  win.addEventListener("keydown", on);
  return () => win.removeEventListener("keydown", on);
}
