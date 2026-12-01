import type { Account } from "@/mygo";
import { aliasAccount, fromAddress, fromEntries, newAliasAccount } from "./Fields";

const labels = { header: "SimpleLogin", other: "Other alias…", create: "New SimpleLogin alias…" };

// Two accounts, one with an identity; 10 aliases on the first, one of them on both, three used.
function accounts(): Account[] {
  const aliases = Array.from({ length: 10 }, (_, i) => ({
    id: 100 + i,
    name: "",
    email: `a${i}@sl.example`,
    lastSent: i < 3 ? 1000 + i : undefined,
  }));
  return [
    { id: 1, email: "me@x.com", identities: [], aliases, simpleLogin: true },
    {
      id: 2,
      email: "work@x.com",
      identities: [{ id: 7, name: "Team", email: "team@x.com" }],
      aliases: [aliases[9]],
      simpleLogin: true,
    },
  ];
}

test("SimpleLogin comes after every account and identity, under its heading, kept short", () => {
  const e = fromEntries(accounts(), 1, 0, 0, labels);
  const ids = e.map((x) => x.id);
  expect(ids.slice(0, 5)).toEqual(["1:0", "", "2:0", "2:7", ""]);
  expect(e[5]).toMatchObject({ id: "sl:header", header: true, label: "SimpleLogin" });
  // the three used, newest first; then the rest behind "Other alias…", and a new one
  expect(ids.slice(6)).toEqual(["sl:102", "sl:101", "sl:100", "sl:other", "sl:new"]);
});

test("the draft's alias comes first, checked, then at most four used last", () => {
  const accs = accounts();
  for (const al of accs[0].aliases ?? []) al.lastSent = 2000 + al.id;
  const e = fromEntries(accs, 1, 0, 105, labels);
  const sl = e.slice(e.findIndex((x) => x.id === "sl:header") + 1).map((x) => x.id);
  expect(sl).toEqual(["sl:105", "sl:109", "sl:108", "sl:107", "sl:106", "sl:other", "sl:new"]);
  expect(e.find((x) => x.id === "sl:105")?.checked).toBe(true);
  expect(e.find((x) => x.id === "1:0")?.checked).toBe(false);
});

test("with no alias ever used, only Other alias and New alias", () => {
  const accs = accounts();
  for (const a of accs) for (const al of a.aliases ?? []) al.lastSent = undefined;
  const e = fromEntries(accs, 1, 0, 0, labels);
  expect(e.slice(e.findIndex((x) => x.id === "sl:header") + 1).map((x) => x.id)).toEqual([
    "sl:other",
    "sl:new",
  ]);
});

test("without SimpleLogin the menu is the accounts and identities alone", () => {
  const accs = accounts().map((a) => ({ ...a, aliases: [], simpleLogin: false }));
  expect(fromEntries(accs, 1, 0, 0, labels).some((x) => x.id.startsWith("sl:"))).toBe(false);
  expect(fromEntries(accounts(), 1, 0).some((x) => x.id.startsWith("sl:"))).toBe(false);
});

test("an alias goes through the draft's account when it can, the pill shows the alias", () => {
  const accs = accounts();
  expect(aliasAccount(accs, 109, 2)).toBe(2);
  expect(aliasAccount(accs, 101, 2)).toBe(1);
  expect(newAliasAccount(accs, 2)).toBe(2);
  expect(fromAddress(accs, 2, 0, 101)).toEqual({ email: "a1@sl.example", title: "a1@sl.example" });
});
