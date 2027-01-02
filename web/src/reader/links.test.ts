import { otherSite } from "./links";

const link = (html: string) => {
  document.body.innerHTML = `<a id="l">${html}</a>`;
  return document.getElementById("l") as HTMLElement;
};

describe("otherSite", () => {
  test("names the site a link's text pretends to lead to", () => {
    expect(otherSite(link("https://bank.example/login"), "evil.test")).toBe("bank.example");
    expect(otherSite(link("www.bank.example"), "login.bank.example")).toBe("");
    expect(otherSite(link("Read more"), "evil.test")).toBe("");
    expect(otherSite(link("report.pdf"), "evil.test")).toBe("");
    expect(otherSite(link("@jane.doe"), "social.test")).toBe("");
    expect(otherSite(link("jane@bank.example"), "evil.test")).toBe("");
  });
  test("reads what shows, not what is hidden in it", () => {
    for (const html of [
      'bank.example<span style="display:none"> or not</span>',
      'bank.example<span style="font-size:0"> x</span>',
      '<span style="opacity:0">see </span>bank.example',
      "bank\u200b.exam\u00adple",
      "bank.example\ufe0f", // a variation selector
      "bank\u034f.example\u3164", // a joiner and a filler that show nothing
      "\u2800bank.example", // a blank of Braille
      "ｂａｎｋ．ｅｘａｍｐｌｅ", // full width
      "bank\u2024example", // a dot that is another character
      "→ bank.example.",
      "« https://bank.example/login »",
    ])
      expect(otherSite(link(html), "evil.test"), html).toBe("bank.example");
  });
  test("is quick with a text made to take long", () => {
    const start = performance.now();
    for (const s of [".", "a.", "@.", " "]) otherSite(link(`${s.repeat(100_000)}a`), "evil.test");
    expect(performance.now() - start).toBeLessThan(2000);
  });
});
