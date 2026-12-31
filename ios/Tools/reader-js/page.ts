// The app's own script beside a mail in the reader's web view. It runs in an isolated content
// world: the mail itself runs none (allowsContentJavaScript is off and Go strips scripts).
// It reuses the desktop reader's quote folding and dark colours (web/src/reader) and reports the
// height, so both readers show a mail alike. Built into ReaderScript.swift by build.ts.
import { adaptDarkMode, guardDarkText } from "../../../web/src/reader/dark";
import { foldQuotes, isTextHTML, opensWithText, plainHTML } from "../../../web/src/reader/frame";

type Options = {
  theme: Parameters<typeof adaptDarkMode>[1];
  plain: boolean;
  fold: boolean;
  /** On paper nothing is measured or fitted: the printer lays the page out. */
  print: boolean;
  expand: string;
  collapse: string;
};

const MAX_HEIGHT = 1 << 20;
const MAX_WIDTH = 4000;
const root = document.documentElement;
const wrap = document.getElementById("godwit-body");
const viewport = document.querySelector<HTMLMetaElement>("meta[name=viewport]");

// biome-ignore lint/suspicious/noExplicitAny: WebKit's bridge has no types here
const bridge = (globalThis as any).webkit?.messageHandlers?.godwit;
const post = (m: object) => bridge?.postMessage(m);

// What reads as a file name, not as a site, when it is all a link says.
const FILE = /\.(?:html?|js|ts|css|pdf|txt|csv|zip|docx?|xlsx?|pptx?|png|jpe?g|gif|md|json|xml|ics)$/i;

/** The host a link's text names when it reads as a web address; "" otherwise. */
function namedHost(text: string): string {
  const m = /^(https?:\/\/)?((?:[\p{L}\p{N}_-]+\.)+\p{L}{2,})(?::\d+)?([/?#]\S*)?$/iu.exec(text.trim());
  if (!m || (!m[1] && !m[3] && FILE.test(m[2]))) return "";
  try {
    return new URL(`http://${m[2]}`).hostname;
  } catch {
    return "";
  }
}

const bare = (h: string) => h.toLowerCase().replace(/^www\./, "");
/** Whether two hosts are one site's: the same, or one under the other. */
const sameSite = (a: string, b: string) => {
  const [x, y] = [bare(a), bare(b)];
  return x === y || x.endsWith(`.${y}`) || y.endsWith(`.${x}`);
};

/** Makes Go's data-href real links, which iOS taps, presses and reads aloud; returns the ones that lie. */
function wireLinks(wrap: HTMLElement): { href: string; shown: string }[] {
  const lies: { href: string; shown: string }[] = [];
  for (const el of [...wrap.querySelectorAll<HTMLElement>("[data-href]")]) {
    const href = el.getAttribute("data-href") ?? "";
    let link = el as HTMLAnchorElement;
    if (el.tagName !== "A" && el.tagName !== "AREA") {
      link = document.createElement("a");
      link.setAttribute("data-href", href);
      link.append(...el.childNodes);
      el.replaceWith(link);
    }
    link.setAttribute("href", href);
    if (!/^https?:$/.test(link.protocol)) continue;
    const shown = namedHost(link.textContent ?? "");
    if (shown && !sameSite(shown, link.hostname)) lies.push({ href: link.href, shown });
  }
  return lies;
}

function start(wrap: HTMLElement, o: Options) {
  if (o.plain) wrap.innerHTML = plainHTML(wrap.textContent ?? "", o.fold);
  else if (isTextHTML(wrap.innerHTML)) wrap.classList.add("godwit-text");
  else {
    if (opensWithText(wrap.innerHTML)) wrap.classList.add("godwit-lead");
    // A mail that paints its own canvas goes to the edges; another keeps off them.
    const first = [...wrap.children].find((e) => e.tagName !== "STYLE");
    const cs = first && getComputedStyle(first);
    const painted =
      cs && (!/^(?:transparent|rgba\(.*, 0\))$/.test(cs.backgroundColor) || cs.backgroundImage !== "none");
    if (!painted) wrap.classList.add("godwit-gutter");
  }
  const lies = wireLinks(wrap);
  if (lies.length > 0) post({ links: lies });
  if (o.fold && !o.plain) {
    wrap.classList.remove("godwit-auto"); // the fold must see the text it hides
    foldQuotes(wrap);
  }
  const folds = [...wrap.querySelectorAll<HTMLDetailsElement>("details.godwit-quote-fold")];
  const name = (f: HTMLDetailsElement) =>
    f.querySelector("summary")?.setAttribute("aria-label", f.open ? o.collapse : o.expand);
  folds.forEach(name);
  // The desktop hands these its iframe; here the document is its own frame.
  const frame = Object.assign(root, { contentDocument: document, contentWindow: window });
  adaptDarkMode(frame as unknown as HTMLIFrameElement, o.theme);
  guardDarkText(frame as unknown as HTMLIFrameElement, o.theme);
  if (o.print) return;

  // The height, once a frame and when it changed. A mail sized by the viewport (vh) grows with the
  // view: a change equal to the view's own last one, with no new content, is that echo and is held.
  let last = "";
  let height = -1;
  let echo = 0;
  let changed = true;
  let queued = 0;
  let fits = 0;
  const measure = () => {
    // A mail wider than the screen is laid out at its own width; WebKit scales the page to fit.
    while (fits < 4) {
      const need = Math.min(MAX_WIDTH, Math.max(root.scrollWidth, wrap.scrollWidth));
      if (need <= root.clientWidth + 1 || !viewport) break;
      fits++;
      viewport.content = `width=${need}`;
      changed = true;
    }
    const px = Math.min(MAX_HEIGHT, Math.ceil(wrap.getBoundingClientRect().height));
    const width = root.clientWidth;
    const now = `${px} ${width}`;
    if (now === last) return;
    if (!changed && echo !== 0 && Math.abs(px - height - echo) <= 1) return;
    changed = false;
    echo = px - root.clientHeight;
    height = px;
    last = now;
    post({ height: px, width });
  };
  const schedule = () => {
    if (queued) return;
    queued = requestAnimationFrame(() => {
      queued = 0;
      measure();
    });
  };
  const contentChanged = () => {
    changed = true;
    schedule();
  };
  new ResizeObserver(schedule).observe(wrap);
  for (const img of document.images) {
    img.addEventListener("load", contentChanged);
    img.addEventListener("error", contentChanged);
  }
  document.addEventListener(
    "toggle",
    (e) => {
      name(e.target as HTMLDetailsElement);
      contentChanged();
    },
    true,
  );
  document.addEventListener("click", (e) => {
    const fold = (e.target as Element | null)?.closest?.(".godwit-quote-rail")?.closest("details");
    if (fold) fold.open = false;
  });
  // Called by the app: the view has a new width, so a wide mail is fitted again.
  Object.assign(globalThis, {
    godwitResized() {
      fits = 0;
      if (viewport) viewport.content = "width=device-width";
      changed = true;
      last = "";
      measure();
    },
  });
  measure();
}

if (wrap && root.dataset.godwit) start(wrap, JSON.parse(root.dataset.godwit));
