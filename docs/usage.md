# Usage

The details behind [the README](../README.md). Button names are as they appear on screen.

## Receipts in the chat

Send a photo, or an image file: JPEG, PNG, WebP or an iPhone's HEIC, up to 20 MB. Whether a HEIC file can be read depends on the model. Each receipt gets a card of its own, with these buttons:

| Button | Does |
|---|---|
| 整筆記 | File it as one expense |
| 拆開記 | File one expense per line; not offered when the lines come to more than the total |
| 全部整筆記 | File every waiting receipt whole, except those with no total or a warning. Shown when two or more wait |
| 名稱, 合計, 分類, 日期 | Correct a field |
| 切換付款方式 | Go to the next payment method |
| 換旅行 | Move this receipt to another trip. The card names the trip whose days fit, when the receipt's day is outside this one |
| 取消 | Drop it |

An expense filed from a card is paid by whoever sent it and shared equally by everyone on the trip.

- When filing fails, the card stays and can be pressed again. Pressing it twice does not file it twice.
- Once filed, the card has 編輯 and 撤銷 for an hour. 撤銷 deletes the expenses and moves the photo to the trash in TREK's files.
- A photo that could not be read is kept: read it again, or fill in the name and the total by hand, and the photo goes with them.

## Typed expenses

In a private chat, a line with a name and an amount gets the same card. The last number is the amount, so `7-11 85` is 85 at 7-11. Without a currency (`¥`, `円`, `NT$`, `元`) the amount is in the trip's. It starts out as 餐飲 paid in cash.

A line such as `拉麵 1200` sent during `/edit` still gets its own card. When the bot has just asked for a new name, it asks which of the two the line is.

## Receipts in the Mini App

拍照 / 上傳收據辨識 fills in the form from a photo. Telegram for Android offers only the gallery for that, so there the Mini App has 拍照 buttons that run the camera in the page; Telegram asks for the camera the first time. A photo the browser cannot open, as a HEIC file outside Safari, has to be sent as JPEG or PNG.

A scanned receipt shows a row for each line and a column for each person:

- Press a person to give them the line, and again to share it. The top of a column gives them every line. With more than four people, each line has a menu instead.
- A line goes to one person, or to everyone ticked under 平分給. To share a line between some of them, use TREK.
- Press a line's name to correct or remove it. ＋ 加品項 adds one that was missed.

How it is filed depends on who has the lines:

| | Filed as |
|---|---|
| Everyone shares all of it | One ordinary expense |
| Someone has a line | One expense split by person, a Ticket (收據) split in TREK |
| 拆成 n 筆分開記 is ticked | One expense per line |

A photo that could not be read can be sent again, or kept for an expense filled in by hand. Switching the trip keeps what is in the form.

## Tax and discounts

The lines of a receipt often do not add up to what was paid.

- **Up to 20% apart:** the difference is taken for tax, a service charge or a discount and spread over the lines, in proportion to their prices.
- **Lines more than 20% short:** the rest becomes a line of its own, 稅金／服務費等, shared by everyone.
- **Lines more than 20% over:** one was probably misread. The lines cannot be given to people until they fit.

One expense per line is stricter about discounts: it is refused whenever the lines come to more than the total.

## Which day

A receipt is filed under the day printed on it. When no day can be read, or it is in the future or outside the trip, it is filed under today, and the card or form says so. On a trip without dates, a day more than a year old counts as misread too.

"Today" in the bot follows the trip: Asia/Tokyo for a JPY trip, Asia/Taipei for any other. `/tz` overrides it. The Mini App uses the phone's own timezone.

## Duplicates

A card or form warns when the day already has an expense, or a split receipt, of the same total. The bot also warns of two waiting receipts with the same day and total. A warning does not stop you from filing.

## Editing

The Mini App can change the name, amount, currency, rate, category, payment method, day, payer and people. `/edit` in the bot can change the name, amount, category and payment method. The lines of a filed receipt can be changed only in TREK.

An expense split by person is locked: its name, category, payment method and (in the Mini App) day can be changed here, and its amounts only in TREK. When one person has every line, it is not locked.

An expense that several people paid for, which only TREK can record, keeps what each of them paid. Its amount, currency and payer can be changed only in TREK, and everything else here as usual.

An expense that nobody shares, which only TREK can record, counts toward the totals and not toward the balances. Editing it leaves it that way, unless people are ticked under 平分給.

Deleting an expense leaves its receipt photo in TREK's files. Only 撤銷 on a card removes both.

## Who paid

When several people paid for an expense, 統計 credits each of them with their part, and 明細 lists the expense under each of them, with what they paid. Parts are shown in whole TWD or JPY and always add up to the amount.

In the CSV export, 付款人 then names all of them, such as `小明、小美`, and the last column, 各自付款, says how much each paid in the expense's currency, such as `小明 800、小美 400`. That column is empty when one person paid.

## What TREK shows differently

- TREK has no field for the payment method, so it is kept in the expense's note, as `PAYMENT:cash`.
- Expenses added in TREK in another currency, without a day, or as a refund are not shown here and are missing from the totals. The balances still count them, because TREK works those out.

## Limits

| | |
|---|---|
| Receipts waiting in the chat | 10 per person, for a day, and 100 MB of photos in all |
| Receipts read at once | 3, for everyone together |
| Photos waiting in the Mini App | 8 for everyone, for 30 minutes |
| Amounts | Whole TWD and JPY |

A restart forgets the trip picked with `/trip`, the timezone set with `/tz` and a scan open in the Mini App. Receipts waiting in the chat, and 編輯 and 撤銷 on filed ones, outlast it only with `STATE_DIR` set; see [Restarts](restarts.md).
