import { renderedText } from "./frame";

// What reads as a file name, not as a site, when it is all a link says.
const FILE =
  /\.(?:html?|js|ts|css|pdf|txt|csv|zip|docx?|xlsx?|pptx?|png|jpe?g|gif|md|json|xml|ics)$/i;

/** The host a link's text names when it reads as a web address; "" otherwise. */
function namedHost(text: string): string {
  const m = /^(https?:\/\/)?((?:[\p{L}\p{N}_-]+\.)+\p{L}{2,})(?::\d+)?([/?#]\S*)?$/iu.exec(
    text.trim(),
  );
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

/**
 * The other site that the text of a link to host names, "" when it names none. It reads what the
 * user does: hidden text and characters that show nothing are no part of the address.
 */
export function otherSite(link: Element, host: string): string {
  const shown = namedHost(renderedText(link).replace(/\p{Cf}/gu, ""));
  return shown && !sameSite(shown, host) ? shown : "";
}
