// Sends "/" to /pt-br/ or /en/. An explicit choice (the `lang` cookie set by the
// flag links) wins; otherwise visitors in Brazil get Portuguese, everyone else English.
export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    if (url.pathname !== "/") return env.ASSETS.fetch(request);

    url.pathname = pickLanguage(request) === "pt-br" ? "/pt-br/" : "/en/";
    return new Response(null, {
      status: 302,
      headers: { Location: url.toString(), "Cache-Control": "private, no-store", Vary: "Cookie" },
    });
  },
};

export function pickLanguage(request) {
  const cookie = request.headers.get("Cookie") || "";
  const chosen = cookie.match(/(?:^|;\s*)lang=(en|pt-br)(?:;|$)/);
  if (chosen) return chosen[1];
  return request.cf?.country === "BR" ? "pt-br" : "en";
}
