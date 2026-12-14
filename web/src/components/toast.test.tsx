import { render } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import { NativeToasts, toast } from "./toast";

const bridge = () => ({ toast: vi.fn(async () => {}) });

test("a page's toasts go to native by its bridge, with their kind", () => {
  const api = bridge();
  const { unmount } = render(<NativeToasts api={api} />);
  toast("Saved");
  toast.error("Failed");
  toast.warning("Careful");
  expect(api.toast.mock.calls).toEqual([
    ["", "Saved"],
    ["error", "Failed"],
    ["warning", "Careful"],
  ]);
  unmount();
  toast("After");
  expect(api.toast).toHaveBeenCalledTimes(3); // no page, no bridge
});
