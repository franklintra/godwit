import type { Account } from "@/mygo";
import { accountLabel, fromAddress, fromEntries } from "./Fields";

// Velari with its attached shared mailbox (ADR 0054), then Belcova with an identity.
const accounts: Account[] = [
  { id: 2, email: "franklin@velarihq.com", name: "Franklin", identities: [] },
  { id: 3, email: "admin@velarihq.com", name: "Velari", parentId: 2, identities: [] },
  {
    id: 8,
    email: "franklin@belcova.fr",
    name: "Franklin",
    identities: [{ id: 5, name: "Belcova", email: "contact@belcova.fr" }],
  },
];

test("an attached account reads as Name <address>, like an identity; a top-level one by its address", () => {
  expect(accountLabel(accounts[0])).toBe("franklin@velarihq.com");
  expect(accountLabel(accounts[1])).toBe("Velari <admin@velarihq.com>");
  expect(accountLabel({ ...accounts[1], name: "" })).toBe("admin@velarihq.com");
  const e = fromEntries(accounts, 2, 0).filter((x) => !x.separator);
  expect(e.map((x) => x.label)).toEqual([
    "franklin@velarihq.com",
    "Velari <admin@velarihq.com>",
    "franklin@belcova.fr",
    "Belcova <contact@belcova.fr>",
  ]);
});

test("the pill keeps the address and its title names the attached account", () => {
  expect(fromAddress(accounts, 3, 0)).toEqual({
    email: "admin@velarihq.com",
    title: "Velari <admin@velarihq.com>",
  });
  expect(fromAddress(accounts, 8, 5)).toEqual({
    email: "contact@belcova.fr",
    title: "Belcova <contact@belcova.fr>",
  });
});
