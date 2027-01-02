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
  });
  test("reads what shows, not what is hidden in it", () => {
    for (const html of [
      'bank.example<span style="display:none"> or not</span>',
      'bank.example<span style="font-size:0"> x</span>',
      '<span style="opacity:0">see </span>bank.example',
      "bank\u200b.exam\u00adple",
    ])
      expect(otherSite(link(html), "evil.test"), html).toBe("bank.example");
  });
});
