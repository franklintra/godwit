import { useEffect } from "react";

// Toasts are native's (internal/kit/toast.go draws them over the page, as the main window's): a page
// only says what to show. Its NativeToasts says which bridge to send them by.

/** A page's bridge to native's toasts: its ComposePage or WitPage. */
export interface ToastBridge {
  toast(kind: string, text: string): Promise<void>;
}

let bridge: ToastBridge | undefined;

const send = (kind: string) => (text: string) => {
  void bridge?.toast(kind, text).catch(() => {}); // a toast lost is no reason to fail what failed
};

/** Shows text as a toast, drawn by native; its kind's icon tells a success, warning or error. */
export const toast = Object.assign(send(""), {
  success: send("success"),
  warning: send("warning"),
  error: send("error"),
});

/** Sends the page's toasts by api, drawn by native in the window's corner. Once per page. */
export function NativeToasts({ api }: { api: ToastBridge }) {
  useEffect(() => {
    bridge = api;
    return () => {
      if (bridge === api) bridge = undefined;
    };
  }, [api]);
  return null;
}
