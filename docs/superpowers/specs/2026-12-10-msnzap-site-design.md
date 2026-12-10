# msnzap.com landing page — design

## Intent

A "commercial-feeling" landing page for MSNZap, the open-source bridge that lets the original Windows Live Messenger 2009 chat over WhatsApp. It should feel like a 2005–2009 software product page in the Frutiger Aero style and lean on MSN nostalgia. Nacif (Ricardo's software company) gets a subtle "made by Nacif" credit with its logo, linking to https://nacif.software/, and nothing more. The site is not styled after Nacif's own site.

## Goals

- Get visitors to download the installer, or to the GitHub repo.
- Bilingual: pt-BR and English, with flag buttons at the top to switch.
- Honest about the risks (WhatsApp may ban accounts, no affiliation with Microsoft or Meta).

## Non-goals

- No blog, accounts, analytics or newsletter in v1.

## Decisions (made with Ricardo)

- **Visual direction:** "Céu & Colina", meaning sky gradient, green hills, soap bubbles and Windows 7 glass window frames. Chosen from 5 directions.
- **Screenshots:** the real Messenger screenshots go inside glass frames, not mock windows.
- **Logo:** a green chat bubble with a phone handset behind a blue Messenger-style buddy, in the translucent "jelly" material. The colours are sampled from the classic MSN logo and saturated (option 4). The wordmark is lowercase `msnzap`, with `msn` in `#015EA9` and `zap` in `#0B9446`. No butterfly. Ricardo accepted the trademark risk of the buddy and handset after being told about it.
- **Hosting:** Cloudflare Workers with static assets. `/` redirects by cookie, then by `cf.country` (BR → `/pt-br/`, otherwise `/en/`). The flags set the cookie.
- **Licence:** the site is MIT. The app stays GPLv3 because `go.mau.fi/libsignal` (pulled in by whatsmeow) is GPLv3, so the distributed binary has to be.

## Approaches considered

1. **Plain static files plus a tiny Worker for `/`** (chosen). There is no build step, and the only dynamic logic is the language pick.
2. **A static-site generator with i18n templates.** It would remove the duplicated markup between the two languages, but adds a toolchain for a two-page site.
3. **Client-side language detection.** It can't see the visitor's country without an API call, and it flashes the wrong language.

## Builder's calls

- `/` without a cookie uses the IP country. An explicit `/en/` or `/pt-br/` URL is always respected.
- The features section is styled as a Messenger contact list. The steps are a Setup-wizard window. A one-time Messenger-style toast ("Mom says: …") appears 2.6 s after load.
- The fonts are Selawik, Microsoft's open-source Segoe UI stand-in, and Nunito 900 for the wordmark. Both are self-hosted under OFL.
- The flags are SVG, not emoji, because Windows doesn't render flag emoji.

## Open items

- Fresh full-window screenshots with demo contacts, one per language, to replace the blurred crops.
- `www.msnzap.com` redirect (only the apex is attached to the Worker).
- The logo mark is pale on the light header bar; it needs a stronger variant.
