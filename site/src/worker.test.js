import { test } from "node:test";
import assert from "node:assert/strict";
import worker, { pickLanguage } from "./worker.js";

const req = (cookie, country) => ({
  headers: new Headers(cookie ? { Cookie: cookie } : {}),
  cf: country ? { country } : undefined,
});

test("visitors in Brazil get Portuguese, everyone else English", () => {
  assert.equal(pickLanguage(req("", "BR")), "pt-br");
  assert.equal(pickLanguage(req("", "US")), "en");
  assert.equal(pickLanguage(req("", "PT")), "en");
  assert.equal(pickLanguage(req("", undefined)), "en");
});

test("the flag choice cookie wins over the country", () => {
  assert.equal(pickLanguage(req("lang=en", "BR")), "en");
  assert.equal(pickLanguage(req("a=1; lang=pt-br", "US")), "pt-br");
  assert.equal(pickLanguage(req("lang=xx", "BR")), "pt-br");
  assert.equal(pickLanguage(req("mylang=pt-br", "US")), "en");
});

test("root redirects and keeps the query string; other paths go to assets", async () => {
  const root = new Request("https://msnzap.com/?ref=x", { headers: { Cookie: "lang=en" } });
  const res = await worker.fetch(root, { ASSETS: { fetch: () => assert.fail("should not hit assets") } });
  assert.equal(res.status, 302);
  assert.equal(res.headers.get("Location"), "https://msnzap.com/en/?ref=x");
  assert.equal(res.headers.get("Cache-Control"), "private, no-store");

  const asset = await worker.fetch(new Request("https://msnzap.com/en/"), { ASSETS: { fetch: () => new Response("ok") } });
  assert.equal(await asset.text(), "ok");
});
