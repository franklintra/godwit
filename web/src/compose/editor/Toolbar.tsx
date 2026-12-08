import { upsertLink } from "@platejs/link";
import { toggleBulletedList, toggleNumberedList } from "@platejs/list-classic";
import {
  type RemixiconComponentType,
  RiArrowGoBackLine,
  RiArrowGoForwardLine,
  RiBold,
  RiCheckLine,
  RiDoubleQuotesL,
  RiFontFamily,
  RiFontSize,
  RiItalic,
  RiLink,
  RiListOrdered,
  RiListUnordered,
  RiStrikethrough,
  RiUnderline,
} from "@remixicon/react";
import type { SlateEditor, TRange } from "platejs";
import {
  Plate,
  useEditorReadOnly,
  useEditorRef,
  useEditorSelector,
  usePlateEditor,
} from "platejs/react";
import { type ReactElement, type ReactNode, useEffect, useRef } from "react";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Separator } from "@/components/ui/separator";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import type { T } from "@/shared/i18n";
import { safeHref } from "./html";
import { LinkPopover } from "./LinkPopover";

type Key = "bold" | "italic" | "underline" | "strikethrough" | "link" | "ul" | "ol" | "blockquote";

const items: {
  key: Key;
  label: string;
  Icon: RemixiconComponentType;
  run(e: SlateEditor): void;
}[] = [
  { key: "bold", label: "compose.bold", Icon: RiBold, run: (e) => e.tf.toggleMark("bold") },
  { key: "italic", label: "compose.italic", Icon: RiItalic, run: (e) => e.tf.toggleMark("italic") },
  {
    key: "underline",
    label: "compose.underline",
    Icon: RiUnderline,
    run: (e) => e.tf.toggleMark("underline"),
  },
  {
    key: "strikethrough",
    label: "compose.strikethrough",
    Icon: RiStrikethrough,
    run: (e) => e.tf.toggleMark("strikethrough"),
  },
  { key: "link", label: "compose.link", Icon: RiLink, run: () => {} },
  {
    key: "ul",
    label: "compose.list",
    Icon: RiListUnordered,
    run: toggleBulletedList,
  },
  {
    key: "ol",
    label: "compose.list_ordered",
    Icon: RiListOrdered,
    run: toggleNumberedList,
  },
  {
    key: "blockquote",
    label: "compose.quote",
    Icon: RiDoubleQuotesL,
    run: (e) => e.tf.toggleBlock("blockquote", { wrap: true }), // BlockquotePlugin's own toggle
  },
];

/**
 * Runs format `key` on the editor as its toolbar button does (the Format menu); false for a key
 * the toolbar has no button for, and for the link, which the editor's ⌘K opens.
 */
export function runFormat(e: SlateEditor, key: string): boolean {
  const it = items.find((i) => i.key === key);
  if (!it || it.key === "link") return false;
  it.run(e);
  e.tf.focus();
  return true;
}

const fontSizes = [
  { label: "", value: "" }, // compose.size_default
  { label: "9 pt", value: "9pt" },
  { label: "10 pt", value: "10pt" },
  { label: "11 pt", value: "11pt" },
  { label: "12 pt", value: "12pt" },
  { label: "13 pt", value: "13pt" },
  { label: "14 pt", value: "14pt" },
  { label: "18 pt", value: "18pt" },
  { label: "24 pt", value: "24pt" },
  { label: "36 pt", value: "36pt" },
];

const fonts = [
  { label: "", value: "" }, // compose.font_default
  { label: "Arial", value: "Arial, sans-serif" },
  { label: "Courier New", value: "'Courier New', Courier, monospace" },
  { label: "Georgia", value: "Georgia, serif" },
  { label: "Helvetica", value: "Helvetica, Arial, sans-serif" },
  { label: "Palatino", value: "Palatino, 'Palatino Linotype', serif" },
  { label: "Tahoma", value: "Tahoma, Verdana, sans-serif" },
  { label: "Times New Roman", value: "'Times New Roman', Times, serif" },
  { label: "Trebuchet MS", value: "'Trebuchet MS', sans-serif" },
  { label: "Verdana", value: "Verdana, sans-serif" },
];

// The browser re-quotes a font list it reads back (`'A B'` becomes `"A B"`), so compare without quotes.
const unquoted = (s: string) => s.replace(/["']/g, "");

// The pressed formats at the selection, space-separated (a string keeps the selector's equality cheap).
function active(e: SlateEditor): string {
  if (!e.selection) return "";
  const marks = e.api.marks() ?? {};
  const list = e.api.above({ match: { type: ["ul", "ol"] } })?.[0].type;
  return [
    marks.bold && "bold",
    marks.italic && "italic",
    marks.underline && "underline",
    marks.strikethrough && "strikethrough",
    e.api.some({ match: { type: "a" } }) && "link",
    list,
    e.api.some({ match: { type: "blockquote" } }) && "blockquote",
  ]
    .filter(Boolean)
    .join(" ");
}

/**
 * Undo and redo, the format toggles (bold, italic, link, bulleted and numbered list, quote) for the Plate editor
 * around it, then the `attach` slot. The link toggle opens the LinkPopover (controlled by the editor, which ⌘K also opens).
 */
export function Toolbar(props: {
  t: T;
  linkOpen: boolean;
  onLinkOpenChange(open: boolean): void;
  attach?: ReactNode;
}) {
  const { t, linkOpen, onLinkOpenChange, attach } = props;
  const editor = useEditorRef();
  const readOnly = useEditorReadOnly();
  const value = useEditorSelector(active, []).split(" ").filter(Boolean);
  const saved = useRef<TRange | null>(null);

  useEffect(() => {
    if (linkOpen) saved.current = editor.selection;
  }, [linkOpen, editor]);
  // A frozen editor (an operation running) closes the dialog; upsertLink would ignore readOnly.
  useEffect(() => {
    if (readOnly && linkOpen) onLinkOpenChange(false);
  }, [readOnly, linkOpen, onLinkOpenChange]);

  const applyLink = (url: string) => {
    if (readOnly) return true; // closes, applies nothing
    const href = safeHref(url);
    if (!href) return false;
    if (saved.current) editor.tf.select(saved.current);
    upsertLink(editor, { url: href });
    editor.tf.focus();
    return true;
  };

  const button = (it: (typeof items)[number]): ReactElement => (
    <ToggleGroupItem
      value={it.key}
      aria-label={t(it.label)}
      // read-only (Wit's lock), the toggles do nothing but keep their look, as the design shows
      className="size-7 min-w-7 rounded-md px-0 text-foreground/80 disabled:opacity-100"
      disabled={readOnly}
      onMouseDown={(e) => e.preventDefault()} // keep the editor's selection
      onClick={() => {
        if (it.key === "link") return;
        it.run(editor);
        editor.tf.focus();
      }}
    >
      <it.Icon className="size-3.75" />
    </ToggleGroupItem>
  );

  const marks = useEditorSelector((e) => {
    const m = e.selection ? e.api.marks() : null;
    return `${m?.fontFamily ?? ""}\n${m?.fontSize ?? ""}`;
  }, []);
  const [currentFontFamily, currentFontSize] = marks.split("\n");
  const canUndo = useEditorSelector((e) => e.history.undos.length > 0, []);
  const canRedo = useEditorSelector((e) => e.history.redos.length > 0, []);

  // Undo or redo in the editor's own history (⌘Z, ⌘⇧Z do the same); a step undone is an edit, saved as one.
  const historyButton = (
    label: string,
    Icon: RemixiconComponentType,
    can: boolean,
    run: () => void,
  ) => (
    <Tooltip>
      <TooltipTrigger
        render={
          <button
            type="button"
            aria-label={t(label)}
            disabled={readOnly || !can}
            onMouseDown={(e) => e.preventDefault()} // keep the editor's selection
            onClick={() => {
              run();
              editor.tf.focus();
            }}
            className="inline-flex size-7 items-center justify-center rounded-md text-foreground/80 hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
          >
            <Icon className="size-3.75" />
          </button>
        }
      />
      <TooltipContent>{t(label)}</TooltipContent>
    </Tooltip>
  );

  const applyMark = (key: "fontFamily" | "fontSize", val: string) => {
    if (saved.current) editor.tf.select(saved.current);
    if (val) editor.tf.addMark(key, val);
    else editor.tf.removeMark(key);
    saved.current = editor.selection; // the mark split the text: the old range points elsewhere
    editor.tf.focus();
  };

  // A menu of a font mark's values, the current one checked; it keeps the editor's selection.
  const fontMenu = (m: {
    mark: "fontFamily" | "fontSize";
    label: string;
    Icon: RemixiconComponentType;
    options: { label: string; value: string }[];
    current: string;
    defaultLabel: string;
    className: string;
  }) => (
    <DropdownMenu
      modal={false}
      highlightItemOnHover={false}
      onOpenChange={(open) => {
        if (open) {
          saved.current = editor.selection;
        } else {
          setTimeout(() => {
            if (saved.current) editor.tf.select(saved.current);
            editor.tf.focus();
          }, 0);
        }
      }}
    >
      <Tooltip>
        <TooltipTrigger
          render={
            <DropdownMenuTrigger
              aria-label={t(m.label)}
              disabled={readOnly}
              onMouseDown={(e) => {
                saved.current = editor.selection;
                e.preventDefault();
              }}
              className="inline-flex size-7 items-center justify-center rounded-md text-foreground/80 hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
            >
              <m.Icon className="size-3.75" />
            </DropdownMenuTrigger>
          }
        />
        <TooltipContent>{t(m.label)}</TooltipContent>
      </Tooltip>
      <DropdownMenuContent
        align="start"
        className={`w-auto max-h-60 overflow-y-auto ${m.className}`}
        onMouseDown={(e) => e.preventDefault()}
      >
        {m.options.map((o) => (
          <DropdownMenuItem
            key={o.value}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => applyMark(m.mark, o.value)}
            style={m.mark === "fontFamily" ? { fontFamily: o.value || "inherit" } : undefined}
            className="flex items-center justify-between gap-3"
          >
            <span className="whitespace-nowrap">{o.label || m.defaultLabel}</span>
            {unquoted(m.current) === unquoted(o.value) && (
              <RiCheckLine className="ml-2 size-3.5 shrink-0 text-primary" />
            )}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );

  return (
    <div className="-ml-1.5 flex flex-wrap items-center gap-0.5">
      {historyButton("compose.undo", RiArrowGoBackLine, canUndo, () => editor.tf.undo())}
      {historyButton("compose.redo", RiArrowGoForwardLine, canRedo, () => editor.tf.redo())}
      <Separator orientation="vertical" className="mx-0.5 h-5 data-vertical:self-center" />
      <ToggleGroup multiple value={value} size="sm" spacing={0.5}>
        {items.map((it) => {
          const trigger = <TooltipTrigger render={button(it)} />;
          return (
            <Tooltip key={it.key}>
              {it.key === "link" ? (
                <LinkPopover
                  open={linkOpen}
                  onOpenChange={onLinkOpenChange}
                  trigger={trigger}
                  onApply={applyLink}
                  t={t}
                />
              ) : (
                trigger
              )}
              <TooltipContent>{t(it.label)}</TooltipContent>
            </Tooltip>
          );
        })}
      </ToggleGroup>
      <Separator orientation="vertical" className="mx-0.5 h-5 data-vertical:self-center" />
      {fontMenu({
        mark: "fontFamily",
        label: "compose.font_family",
        Icon: RiFontFamily,
        options: fonts,
        current: currentFontFamily,
        defaultLabel: t("compose.font_default"),
        className: "min-w-56",
      })}
      {fontMenu({
        mark: "fontSize",
        label: "compose.font_size",
        Icon: RiFontSize,
        options: fontSizes,
        current: currentFontSize,
        defaultLabel: t("compose.size_default", "14 pt"),
        className: "min-w-44",
      })}
      {attach && (
        <>
          <Separator orientation="vertical" className="mx-1.5 h-5 data-vertical:self-center" />
          {attach}
        </>
      )}
    </div>
  );
}

/** The toolbar while no editor shows (a review or Wit writing in its place): every toggle off. */
export function IdleToolbar({ t, attach }: { t: T; attach?: ReactNode }) {
  const editor = usePlateEditor({ plugins: [] });
  return (
    <Plate editor={editor} readOnly>
      <Toolbar t={t} linkOpen={false} onLinkOpenChange={() => {}} attach={attach} />
    </Plate>
  );
}
