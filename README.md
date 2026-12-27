# Noccounting

A travel expense tracker for Telegram, backed by your own self-hosted [TREK](https://github.com/liketrek/TREK) instance.

It is a bot and a Mini App. Send a photo of a receipt, or a line such as `拉麵 1200`, and it is filed as an expense on a TREK trip. TREK holds every expense, so there is no second database.

## Why not TREK alone

TREK has bookkeeping pages of its own, called Costs, and they do more than noccounting in most ways. Noccounting is for the part that is slow there: getting a day's receipts in from a phone.

- Several receipt photos can be sent at once, each read by an LLM and filed from its own card in the chat.
- A receipt can be filed as one expense per line, or split line by line between people, with its tax or discount spread over the lines.
- Whoever sends the receipts does not have to sign in to TREK, only be on the trip there.

What is left out here is done in TREK, on the same expenses. [The table below](#bot-mini-app-and-trek-compared) shows which does what.

## Quick start

You need a TREK instance (CI tests against [the version named here](internal/repository/trek/testdata/Dockerfile)), a bot token from [@BotFather](https://t.me/BotFather), and a TREK account for the bot alone: no two-factor sign-in, and not a person's own.

1. Copy [`.env.example`](.env.example) to `.env` and fill it in. `USER_MAPPING` says who may use the bot; without it nobody can.
2. Run the image (amd64 or arm64):

   ```sh
   docker run -d -p 8080:8080 --env-file .env omegaatt36/noccounting
   ```

3. In TREK, add the bot's account to a trip in TWD or JPY, with the people in `USER_MAPPING`. Remove the account when the trip ends: the bot sees only the trips it is on.
4. Send the bot `/trip` to pick the trip, then a receipt or `拉麵 1200`.

Reading receipts also needs `LLM_API_KEY` and `LLM_BASE_URL`. The Mini App needs `WEBAPP_URL`, an `https` address that reaches port 8080; `/start` then has a button that opens it.

## Using it

### Bot

| Send | To |
|---|---|
| a photo or image file | Scan a receipt |
| `拉麵 1200`, `計程車 ¥2,300` | File an expense, in a private chat |
| `/trip` | Switch trip |
| `/today` | See today's spending by category |
| `/edit` | Edit or delete one of the last five expenses |
| `/summary` | See balances and suggested transfers |
| `/rate` | See the exchange rates |
| `/tz` | Set the timezone |
| `/cancel` | Stop typing a value, or drop the receipts that wait |
| `/start`, `/help` | Open the Mini App, list the commands |

Both a receipt and a typed line get a card to check first. Nothing is filed until you press 整筆記 (file it whole) or another filing button.

### Mini App

| Tab | For |
|---|---|
| 記帳 | Log an expense, or scan a receipt and give its lines to people |
| 明細 | Search and filter expenses, edit or delete one, see or add its receipt photo |
| 統計 | Spending by category, payment method, day and payer, and a CSV export |
| 結算 | Who owes whom, and 記下已轉帳 to record a transfer as paid |

[docs/usage.md](docs/usage.md) has the details: what a card can do, how a receipt is split, which day it is filed under, and what can be edited where.

## Bot, Mini App and TREK compared

TREK here is version 5.3.0, from its own documentation and source.

| | Bot | Mini App | TREK |
|---|---|---|---|
| **Adding** | | | |
| Type an expense | Name and amount | Yes | Yes |
| Scan receipts | Up to 10 waiting | One at a time | One at a time, with its AI Parsing addon |
| Category and payment method read from the receipt | Yes | Yes | No |
| Correct a misread line | No, only the total | Yes | Yes |
| One expense per receipt line | Yes | Yes | No |
| Warn of a receipt filed before, or a day outside the trip | Yes | Yes | No |
| **Who pays and who shares** | | | |
| Paid by | The sender | Anyone in `USER_MAPPING` | Anyone on the trip, or several people |
| Split between | Everyone, equally | Chosen people, equally | Chosen people, equally or by amount, percent or shares |
| Split a receipt by line | No | Each line to one person or to all who share | Each line to any people |
| Tax or discount spread over the lines | Tax only | Yes | No, the total is the sum of the lines |
| Currencies | TWD, JPY | TWD, JPY | 165 |
| Exchange rate | Automatic | Automatic, or typed | Automatic |
| Refunds, notes | No | No | Yes |
| **Afterwards** | | | |
| Edit | Name, amount, category, payment method | Also day, payer, people, currency and rate | Everything |
| Edit the amounts of an expense split by person | No | No | Yes |
| Delete | Yes | Yes | Yes |
| Undo a receipt and its photo together | For an hour | No | No |
| Payment method (cash, card, IC card, e-payment) | Yes | Yes | No field, shows in the note |
| Receipt photos | Attached by the scan | See the first, add more | See, add and remove, PDFs too |
| **Looking back** | | | |
| Totals | Today, by category | By category, payment method, day and payer | By category, day and payer |
| Search and filter | No | Yes | Yes |
| CSV export | No | Yes | Yes |
| Balances and suggested transfers | Yes | Yes | Yes |
| Record a transfer as paid | No | A suggested one | Any amount |
| Works offline | No | No | Yes, except receipt photos |

Two gaps are on purpose. An expense whose people each owe an amount of their own has those amounts changed only in TREK, because noccounting cannot work them out again. And only TWD and JPY are supported: a trip in another currency is not offered at all.

## Configuration

Environment variables only.

| Variable | Default | |
|---|---|---|
| `TELEGRAM_BOT_TOKEN` | required | |
| `TREK_URL` | required | The instance's root, such as `https://trek.example.com`. `http` only for localhost or a Kubernetes service (`*.svc.cluster.local`) |
| `TREK_EMAIL`, `TREK_PASSWORD` | required | The bot's own TREK account |
| `USER_MAPPING` | empty | Who may use the bot: `telegram_id:trek_user_id:nickname,...` |
| `WEBAPP_URL` | empty | The Mini App's public address, for the button on `/start` |
| `PORT` | `8080` | Serves the Mini App and the health checks |
| `LLM_API_KEY`, `LLM_BASE_URL` | empty | An OpenAI-compatible API with a model that reads images. Scanning is off unless both are set |
| `LLM_MODEL` | `gemini-helium` | |
| `LLM_REASONING_EFFORT` | empty | `low`, `medium` or `high`, only for a model that takes it |
| `POLLER` | `long` | `webhook` also needs the next two |
| `WEBHOOK_PUBLIC_URL` | empty | The `https` address Telegram posts to; give it a random path |
| `WEBHOOK_SECRET_TOKEN` | empty | `A-Za-z0-9_-`, checked on every request |
| `WEBHOOK_LISTEN` | `:8081` | Where the webhook server listens |
| `STATE_DIR` | empty | A directory that keeps the receipts waiting in the chat over a restart. Without it a restart forgets them. See [docs/restarts.md](docs/restarts.md) |
| `LOG_LEVEL` | `INFO` | `DEBUG`, `INFO`, `WARN` or `ERROR` |
| `DEV_MODE` | `false` | `true` skips the Mini App's Telegram sign-in and listens on 127.0.0.1 only |

Exchange rates come from [FinMind](https://finmindtrade.com/) and need no key.

## Health checks

| Route | Meaning |
|---|---|
| `/health` | The process is up. Use it for liveness. |
| `/ready` | TREK answers. A TREK outage turns it to 503 within a minute, without making a liveness probe restart the process, also when TREK is down as noccounting starts. |

The image's `HEALTHCHECK` runs `noccounting healthcheck`, which asks `/ready` on `PORT`; the image is distroless, so there is no `curl` to do it. A TREK account that is refused, for a wrong password or a second factor, does end the process.

## Development

Requires Go 1.27+, [`task`](https://taskfile.dev), [`go-enum`](https://github.com/abice/go-enum) and the [Tailwind CSS v4 standalone CLI](https://tailwindcss.com/blog/standalone-cli) as `tailwindcss`. `templ`, the TypeScript compiler and the linter are pinned in `go.mod` and run through `go tool`.

```sh
task generate  # templ, TypeScript and CSS output, none of it checked in; needed before the rest
task run       # run it with .env
task build     # generate, then build bin/noccounting
task test      # unit tests, plus what needs Chrome (browser end-to-end) or Docker (a real TREK), skipped without it
task e2e       # the browser tests alone
task trek      # the tests against a real TREK alone
task lint
task mutate -- internal/service/expense/service.go  # break a file in small ways and list what no test notices
node --experimental-vm-modules --test web/ts/*.test.mjs  # the Mini App's own tests, after task generate
```

The tests against a real TREK start one in Docker with [testcontainers](https://golang.testcontainers.org/) and remove it afterwards; the first run downloads its image. `go test -short ./...` leaves them out. In CI, a missing Chrome or Docker fails the tests instead of skipping them.

The Mini App is served under a strict Content-Security-Policy: no inline scripts, and only `telegram.org`'s SDK from outside. htmx is vendored in `static/` (`task htmx` re-downloads it) rather than loaded from a CDN. The page follows Telegram's light or dark theme.

## License

[MIT](LICENSE)
