# Push notifications

While the app is open, or kept alive on Android with
[Stay connected in the background](../getting-started/app.md#settings), it
receives permission prompts, questions and finished turns from the daemon over
the VPN.
Once the app is closed, and on iOS as soon as it leaves the foreground (see
[iOS background behavior](../reference/ios-background.md)), only the
platform push service can reach it. That needs a server holding the app's push
credentials: the push relay. Without a relay, alerts arrive only while the app
is open.

A push goes only to phones that are not connected to that machine at that
moment; a connected app gets the same event over the socket instead.

## What the relay sees

The daemon encrypts a notice (session title, machine name, the kind of
attention needed) with a key agreed at pairing and posts the ciphertext to the
relay. The relay checks a signed grant and forwards the ciphertext through FCM
to the phone, which decrypts it and shows the notification. The relay cannot
read a notice, and neither can Google or Apple on the way. The relay keeps no
list of phones: the push token travels inside the grant the daemon presents.
The app fetches the details from your machine when you open it. See
[Security](../reference/security.md) for the relay's place in the model.

## What a notification says

A notification names the session, then the machine on a line of its own,
and says what the session needs:

> **Fix the login redirect**<br>
> **desk**<br>
> needs a permission approval

**One stack per machine.** The phone folds the notifications of a machine
into one stack; the newest is on top, with the machine on its second line,
and tapping the stack opens it to one line per session. Two machines make
two stacks. A session has one notification at a time: a newer one takes the
place of its older one, so a session that needed an approval and has since
finished shows "finished", not both. App builds up to 1.4.1 (27) made every
session a stack of its own, so nothing ever folded together.

**Settings → Show session names in notifications** is on by default. Turn it
off and a notification says only that a session needs you ("A session needs a
permission approval"), with no title and no machine, for anyone who can see
your lock screen; all of them then share one stack, since nothing may say
which machine one is from. The switch changes what the phone shows; what travels is
sealed either way. It needs app 1.2.

On iOS a push that arrives while the app is closed is opened by a small
extension inside the app, on the phone. Two cases still show the relay's own
fixed text, "A session needs your attention":

- the phone has been restarted and not unlocked since (the key is not
  readable until the first unlock);
- the app is older than 1.2.

Such a notification is not in its machine's stack either: the phone could
not read which machine it is from.

On Android the machine is in the notification's header line. Android folds
the notifications of an app together by itself once there are four.

Tapping a notification opens the session it is about.

## Use the hosted relay

A hosted relay runs at `relay.zerkersec.io`. Supporters get a personal relay
URL from <https://zerkersec.io/supporter>, of the form

```
https://PH-XXXX-XXXX-XXXX-XXXX@relay.zerkersec.io
```

The part before the `@` is your relay credential. The app sends it to the relay
as a bearer token. The phone gets the URL with the credential; each daemon gets
the base URL without it, as shown below.

1. On the phone, open **Settings → Push relay**, paste the URL and tap
   **Connect**. The app asks for notification permission, fetches a grant from
   the relay, and hands that grant to every paired machine.
2. On each machine, set the relay's base URL (without the credential) in
   `~/.config/porthole/config.toml` and restart the daemon:

    ```toml
    [push]
    relay_url = "https://relay.zerkersec.io"
    ```

    ```sh
    systemctl --user restart porthole                                    # Linux and WSL2
    launchctl kickstart -k "gui/$(id -u)/io.zerkersec.porthole.daemon"  # macOS
    ```

    A daemon with an empty `relay_url` refuses push registrations. The app then
    shows the relay as connected, but that machine never pushes.

## Run your own

The app accepts any relay URL of the form `https://[credential@]host[/path]`.
See [Self-hosting the push relay](../self-host/relay.md). A relay you run needs
an app built against your own Firebase project; see
[Build the app yourself](../self-host/app.md).

## Relay status in Settings

| Shown as | Meaning |
|---|---|
| Relay: connected | A grant is held and renews itself. Push is on. |
| Relay: not active | The relay refused the credential (HTTP 402: not active, lapsed, or unknown). Check it with whoever runs the relay. |
| Relay: could not verify | The relay could not be reached. The app keeps the last grant if it has one and retries. |

Grants last at most 30 days and the app renews one within three days of its
expiry. If the relay answers a push with 401, 403 or 410 (invalid grant,
blocked device, push token gone), the daemon drops the grant it holds for that
phone, and the phone hands it a fresh one the next time the app connects. A
429 (too many pushes in a minute or a day) drops only that push; before daemon
0.3.1 it dropped the grant as well. **Re-check** forces a renewal now. **Remove relay** forgets the URL and tells
every machine to stop pushing.

## What is pushed

The daemon pushes the same notices the app shows live: a permission prompt, a
question, or a finished turn, once per wait, and only for sessions you opened
from the phone in the last seven days or started from the app (see [Status and attention](sessions.md#status-and-attention)).

## Per-machine control

**Machines → Mute notifications** drops that machine's grant, so it neither
pushes nor raises live alerts. Unmuting restores it. The **Push notifications**
switch in Settings turns push off for every machine without forgetting the
relay.

## Builds without push

Push works only when the Firebase options are compiled into the app. Store
builds have them. A build made without
`--dart-define-from-file=dart_defines/store.json` has no **Push relay** field
in Settings and shows a note saying so. Notifications still work while the app
is open, and on Android with **Stay connected in the background**.
