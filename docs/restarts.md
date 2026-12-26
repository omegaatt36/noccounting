# Restarts

Set `STATE_DIR` to a directory and a restart, a deployment included, forgets no receipt that is still to be filed. Without it noccounting keeps them in memory only.

| | After a restart |
|---|---|
| A receipt or typed line waiting for its buttons | Works as before, with what was changed on its card and its photo |
| A receipt whose filing failed | The same, and pressed again it is still not filed twice |
| 編輯 and 撤銷 on a filed receipt | Work for the rest of their hour |
| A photo that was being read | Its card offers 再辨識一次. It is not read again by itself: a photo that took the process down would do so on every start |
| A receipt that was being filed | Its card says so. Pressing the same button again does not file it twice |
| A value being typed, the `/trip` and `/tz` picks, a scan open in the Mini App | Forgotten |

A photo stays in its file until the receipt is filed, so waiting receipts take next to no memory either.

## The directory

- The image runs as uid 65532, which has to be able to write there. When it cannot, noccounting logs an error and runs as if `STATE_DIR` were not set.
- One noccounting at a time may use it. On Kubernetes that means the `Recreate` strategy.
- The files hold what is on the receipts and the Telegram and TREK ids they belong to, no tokens or passwords, and only noccounting's own account can read them. They are removed once the receipt is filed or cancelled, or after a day.
- A file that cannot be read, or that a newer version wrote, is logged and left alone for a day.
