# Noccounting

A travel expense tracker for Telegram, backed by your own self-hosted [TREK](https://github.com/mauriceboe/TREK) instance.

Log expenses from a Mini App, scan receipts with an LLM (filed whole, one expense per line with the tax spread over them, or, in the Mini App, one expense split line by line between people: A's lotion, B's eye drops, the bag shared), and see who owes whom. Every expense lives in a TREK trip, so there is no second database.

## Install

Requires Go 1.27+, [`templ`](https://templ.guide), [`tsgo`](https://github.com/microsoft/typescript-go), the [Tailwind CSS v4 standalone CLI](https://tailwindcss.com/blog/standalone-cli) and [`task`](https://taskfile.dev).

```sh
git clone https://github.com/omegaatt36/noccounting
cd noccounting
task build
```

Or with Docker (amd64 / arm64):

```sh
docker run -d -p 8080:8080 \
  -e TELEGRAM_BOT_TOKEN -e TREK_URL -e TREK_EMAIL -e TREK_PASSWORD -e USER_MAPPING \
  omegaatt36/noccounting
```

## Quick Start

Copy `.env.example` to `.env`, fill it in, then:

```sh
task run
```

- Add the bot's TREK service account to a trip, then send `/trip` to pick it. A receipt sent under the wrong trip can be moved with 換旅行 on its card, which names the trip whose days fit; in the Mini App, switching the trip keeps what is in the form.
- Open the Mini App to log expenses, or send a receipt photo to the bot. Its tabs are 記帳 (log), 明細 (search, filter, edit or delete, and see or add a receipt photo), 統計 (spending by category, method, day and payer) and 結算 (who owes whom, with 記下已轉帳 to record a suggested transfer as paid in TREK).
- On Android, Telegram's file picker offers only the gallery, so the Mini App has its own 拍照 buttons that run the camera in the page (Telegram asks to use the camera the first time).
- A receipt that could not be read keeps its photo: read it again, or fill in the name and the total by hand and the photo goes with them.
- A scanned receipt in the Mini App shows a row for each line and a column for each person: press a person to give them the line, press again to share it, or give them every line from the top of their column. With more than four people each line has a menu instead. It is filed as one expense paid by the payer, with tax or a discount on the whole receipt spread over the lines, and TREK shows it as a 收據 split with each person's amount worked out as TREK does. Such an expense's name, category, payment method and day can be edited here, and its amounts only in TREK; when one person has every line, all of it can be edited here. A receipt left shared by everyone is an ordinary expense, whose lines in TREK also carry the tax or discount so that they add up to what was paid, and 拆成 n 筆分開記 files one expense per line.
- Send `/summary` to see who owes whom in the chat.
- When the Mini App misreads a scanned line, press its name to correct or remove it; ＋ 加品項 adds one that was missed.
- A receipt scanned in the Mini App is checked as the bot does: a note says when its day does not fit the trip, or when the day already has an expense of the same total.

## Commands

| Command | Action |
|---|---|
| `/trip` | Switch trip |
| `/today` | Today by category |
| `/summary` | Balances and transfers |
| `/rate` | Exchange rates |
| `/edit` | Edit recent expenses; a line such as `拉麵 1200` typed meanwhile still gets its own card, and one typed as the new name is asked about |
| `/tz` | Set timezone; without one, a JPY trip uses Asia/Tokyo and any other Asia/Taipei |
| *text* | `拉麵 1200` or `計程車 ¥2,300` in a private chat gets the same card as a receipt |
| *photo* | Scan a receipt, sent as a photo or as an image file (JPEG, PNG, WebP or an iPhone's HEIC, up to 20 MB); photos sent together (up to 10, read three at a time) each get their own confirmation, which waits up to a day, stays to press again when filing fails, and turns into what was filed with 編輯 and 撤銷 buttons for an hour (撤銷 deletes the expenses and moves the photo to TREK's trash); a card warns when the day already has an expense, or a split receipt, of the same total; with two or more waiting, 全部整筆記 files every one whole except those with no total or a warning |

Currencies are TWD and JPY, with rates from [FinMind](https://finmindtrade.com/). Categories and payment methods follow TREK's own sets.

## Configuration

Environment variables only:

```sh
TELEGRAM_BOT_TOKEN=...
TREK_URL=https://trek.example.com   # https, no trailing slash; http only for localhost or *.svc.cluster.local
TREK_EMAIL=bot@example.com          # dedicated account, no 2FA
TREK_PASSWORD=...

# optional
USER_MAPPING=telegram_id:trek_user_id:nickname,...
WEBAPP_URL=https://your-webapp-url.com
PORT=8080
POLLER=long                         # or "webhook", which also needs the three below
WEBHOOK_PUBLIC_URL=...              # https URL Telegram posts to, with a random path
WEBHOOK_SECRET_TOKEN=...            # A-Za-z0-9_-, checked on every request
WEBHOOK_LISTEN=:8081                # where the webhook server binds
DEV_MODE=false                      # skips Telegram auth; listens on 127.0.0.1 only
LOG_LEVEL=INFO
LLM_API_KEY=...                     # OpenAI-compatible vision API, for receipts
LLM_BASE_URL=...
LLM_MODEL=gemini-helium
LLM_REASONING_EFFORT=               # low | medium | high, only for a reasoning model
```

The bot logs in as its own TREK account and sees only the trips it is added to. Add it when a trip starts and remove it when it ends.

## Health checks

| Route | Meaning |
|---|---|
| `/health` | The process is up. Use it for liveness. |
| `/ready` | TREK answers. A TREK outage turns it to 503 without making a liveness probe restart the process, also when TREK is down as noccounting starts. |

The image's `HEALTHCHECK` runs `noccounting healthcheck`, which asks `/ready` on `PORT`; the image is distroless, so there is no `curl` to do it.

## Development

```sh
task generate  # templ, TypeScript and CSS output, none of it checked in
task test      # unit tests, plus browser end-to-end tests that need Chrome (skipped without it)
task e2e       # the browser tests alone
```

The Mini App is served under a strict Content-Security-Policy: no inline scripts, and only `telegram.org`'s SDK from outside. htmx is vendored in `static/` (`task htmx` re-downloads it) rather than loaded from a CDN. The page follows Telegram's light or dark theme.

## License

[MIT](LICENSE)
