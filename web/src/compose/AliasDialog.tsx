import { useEffect, useState } from "react";
import { Button } from "@/components/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import type { Alias, AliasOptions } from "@/mygo";
import type { T } from "@/shared/i18n";

/** What a new alias is: random, or a prefix with one of SimpleLogin's suffixes. */
export interface NewAlias {
  random: boolean;
  prefix: string;
  signedSuffix: string;
  note: string;
}

/**
 * The dialog that creates a SimpleLogin alias to send from (ADR 0053): random, or custom with a
 * prefix and one of the suffixes SimpleLogin offers (asked when it opens).
 */
export function AliasDialog({
  open,
  options,
  create,
  onCreated,
  onClose,
  t,
}: {
  open: boolean;
  options(): Promise<AliasOptions>;
  create(a: NewAlias): Promise<Alias>;
  onCreated(a: Alias): void;
  onClose(): void;
  t: T;
}) {
  const [random, setRandom] = useState(true);
  const [prefix, setPrefix] = useState("");
  const [suffix, setSuffix] = useState("");
  const [note, setNote] = useState("");
  const [opts, setOpts] = useState<AliasOptions>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    if (!open) return;
    setError("");
    setOpts(undefined);
    options()
      .then((o) => {
        setOpts(o);
        setSuffix((s) => s || o.suffixes?.[0]?.signedSuffix || "");
      })
      .catch((e) => setError(e instanceof Error ? e.message : String(e)));
  }, [open, options]);
  const ready = random || (prefix.trim() !== "" && suffix !== "");
  const submit = async () => {
    if (!ready || busy) return;
    setBusy(true);
    setError("");
    try {
      onCreated(await create({ random, prefix: prefix.trim(), signedSuffix: suffix, note }));
      setPrefix("");
      setNote("");
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent size="md" close={t("common.close")}>
        <DialogHeader>
          <DialogTitle>{t("compose.alias.title")}</DialogTitle>
          <DialogDescription>{t("compose.alias.desc")}</DialogDescription>
        </DialogHeader>
        <div className="grid gap-3 text-sm">
          <div className="flex gap-4">
            <label className="flex items-center gap-1.5">
              <input type="radio" checked={random} onChange={() => setRandom(true)} />
              {t("compose.alias.random")}
            </label>
            <label className="flex items-center gap-1.5">
              <input
                type="radio"
                checked={!random}
                disabled={!opts?.canCreate}
                onChange={() => setRandom(false)}
              />
              {t("compose.alias.custom")}
            </label>
          </div>
          {!random && (
            <div className="flex items-center gap-1">
              <Input
                aria-label={t("compose.alias.prefix")}
                placeholder={t("compose.alias.prefix")}
                value={prefix}
                onChange={(e) => setPrefix(e.target.value)}
              />
              <select
                aria-label={t("compose.alias.suffix")}
                className="h-8 rounded-md border bg-transparent px-2"
                value={suffix}
                onChange={(e) => setSuffix(e.target.value)}
              >
                {(opts?.suffixes ?? []).map((s) => (
                  <option key={s.signedSuffix} value={s.signedSuffix}>
                    {s.suffix}
                  </option>
                ))}
              </select>
            </div>
          )}
          <div className="grid gap-1">
            <Label>{t("compose.alias.note")}</Label>
            <Input value={note} onChange={(e) => setNote(e.target.value)} />
          </div>
          {error && <p className="text-destructive text-xs">{error}</p>}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <Button disabled={!ready || busy} onClick={submit}>
            {t("compose.alias.create")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** An alias of AliasPicker's list, with the accounts that can send from it. */
export interface PickableAlias {
  alias: Alias;
  accounts: number[];
}

/**
 * "Other alias…" of the From menu (ADR 0053): every alias, filtered as one types on its address,
 * name and note, used last first; choosing one sends the draft from it.
 */
export function AliasPicker({
  open,
  aliases,
  onPick,
  onClose,
  t,
}: {
  open: boolean;
  aliases: PickableAlias[];
  onPick(a: PickableAlias): void;
  onClose(): void;
  t: T;
}) {
  const [query, setQuery] = useState("");
  useEffect(() => {
    if (open) setQuery("");
  }, [open]);
  const q = query.trim().toLowerCase();
  const shown = aliases
    .filter(
      (x) =>
        !q || [x.alias.email, x.alias.name, x.alias.note].some((f) => f?.toLowerCase().includes(q)),
    )
    .sort(
      (x, y) =>
        (y.alias.lastSent ?? 0) - (x.alias.lastSent ?? 0) ||
        x.alias.email.localeCompare(y.alias.email),
    );
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent size="md" close={t("common.close")}>
        <DialogHeader>
          <DialogTitle>{t("compose.alias.pick.title")}</DialogTitle>
        </DialogHeader>
        <Input
          autoFocus
          aria-label={t("compose.alias.pick.search")}
          placeholder={t("compose.alias.pick.search")}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && shown.length > 0) onPick(shown[0]);
          }}
        />
        <ul className="max-h-80 overflow-y-auto text-sm" aria-label={t("compose.alias.pick.title")}>
          {shown.map((x) => (
            <li key={x.alias.id}>
              <button
                type="button"
                className="flex w-full flex-col items-start rounded-md px-2 py-1.5 text-left hover:bg-(--hover-tint)"
                onClick={() => onPick(x)}
              >
                <span className="truncate">{x.alias.email}</span>
                {(x.alias.name || x.alias.note) && (
                  <span className="truncate text-muted-foreground text-xs">
                    {[x.alias.name, x.alias.note].filter(Boolean).join(" · ")}
                  </span>
                )}
              </button>
            </li>
          ))}
          {shown.length === 0 && (
            <li className="px-2 py-1.5 text-muted-foreground">{t("compose.alias.pick.none")}</li>
          )}
        </ul>
      </DialogContent>
    </Dialog>
  );
}
