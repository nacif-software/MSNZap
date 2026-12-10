# msnzap.com

The MSNZap landing page: a static site in English and Brazilian Portuguese, served by a Cloudflare Worker with static assets.

```
public/en/       English page
public/pt-br/    Portuguese page
public/assets/   CSS, JS, icon sprite, fonts, logo and screenshots
public/_og/      template used to render og-en.png / og-pt-br.png (noindex)
src/worker.js    picks the language for "/"
```

## Language on "/"

Only the bare root runs the Worker (`run_worker_first: ["/"]`); every other path is a static asset.

1. A `lang` cookie (`en` or `pt-br`) wins. The flag links in the header set it.
2. Otherwise visitors whose IP is in Brazil (`request.cf.country === "BR"`) go to `/pt-br/`.
3. Everyone else goes to `/en/`.

The redirect is a `302` with `Cache-Control: private, no-store`, so it's never cached at the edge.

## Develop

```sh
npm install
npm run dev     # http://localhost:8787
npm test        # worker language-selection tests
```

`wrangler dev` uses your real location for `cf.country`. To test the other language, click a flag or send a cookie: `curl -I -H "Cookie: lang=en" localhost:8787/`.

To regenerate the share images after changing the hero, with `npm run dev` running:

```sh
for l in en pt-br; do
  "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" --headless=new --hide-scrollbars \
    --window-size=1200,630 --virtual-time-budget=3000 --screenshot=public/og-$l.png "http://localhost:8787/_og/#$l"
done
```

## Deploy

```sh
npx wrangler login
npm run deploy
```

Then attach the domain, either in the dashboard (Workers → msnzap-site → Domains) or by adding this to `wrangler.jsonc` before deploying:

```jsonc
"routes": [{ "pattern": "msnzap.com", "custom_domain": true }]
```

## Licenses

The site's code is MIT (see `LICENSE`). The MSNZap app itself is GPLv3. Fonts: Selawik and Nunito, both SIL OFL 1.1 (`public/assets/fonts/OFL-*.txt`). Icons: Lucide (ISC). The screenshots show the real Windows Live Messenger 2009 client with MSNZap.
