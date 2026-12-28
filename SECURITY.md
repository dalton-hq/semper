# Security

Semper keeps what your agents report and holds the keys that reach them, so a security problem matters. Thank you for reporting one.

## Report it privately

Do not open a public issue. Report it through GitHub's private vulnerability reporting:

https://github.com/dalton-hq/semper/security/advisories/new

Say what you found, how to reproduce it, and what someone could do with it. Never include a real token, key or password: a made-up one shows the problem as well.

We read every report, answer as soon as we can, say what we will do, and tell you when a fix ships. We credit you in the advisory unless you ask us not to.

## What counts

Anything that breaks the README's "How it stays safe", for example:

- a token, cookie, key or decrypted credential that ends up in a log, an error, the database, a crash or the page;
- a credential sent to a host outside its allowlist, or along a redirect;
- an answer, send or approval that happens without the person's click;
- another program, a web page or another user on the machine reaching the daemon on 127.0.0.1 or its Unix socket;
- a call to the connector's public door that gets in without a connection you allowed, or that reaches anything but the connector;
- an agent's message or a page it wrote that runs code in Semper's window.

Bugs in the platforms themselves go to their makers.

## What Semper does not protect against yet

- **A program you run as yourself.** It can read your files, Semper's among them. So can anyone who can sign in as you.
- **Another user of this computer, while Semper is closed.** A port on 127.0.0.1 belongs to whoever takes it first. When Semper does not run, another user can take its ports. This is what they get:
  - **Your agents' calls, with their tokens, if you run the way in yourself**: your Funnel, `tailscale serve`, or your own tunnel. It leads to the port whether Semper runs or not. On a shared computer, turn it off before you quit Semper: `tailscale funnel --https=443 off`, `tailscale serve --https=443 off`, or stop your tunnel. A tunnel of yours that leads to Semper's hooks is the same. Semper cannot turn these off for you.
  - **Nothing through the Semper relay or the Cloudflare tunnel Semper runs.** On macOS and Linux that tunnel leads to a private file in your Semper folder, which only you can open. On Windows it still leads to the port: turn the connection off before you quit.
  - **A page that looks like Semper.** If you open or reload Semper's address in a browser while Semper is closed, their page can show there, and read what that browser kept for Semper: your settings, and the last messages you sent to several agents at once. It cannot copy your sign-in: the browser uses it and shows it to no page. But a page of theirs that stays open can use it there. Once your Semper runs again, that page can do what you can do in Semper, until you close it and Semper starts anew. So close a page of Semper's that looks wrong, and open Semper with the app or with `semper open`: both ask your own Semper first. When Semper starts and another user has its port, it says so and signs every browser out.
- **Another user who reads the sign-in link first.** `semper open` gives the link to your browser on a command line, which other users of the computer can see for a moment. It works once. If somebody uses it before you, your browser says so, and their sign-in ends at that moment. `semper open --print` starts no browser, so it shows the link to no one but you.
- **A flood at your public address.** The agents you allowed keep working. Connecting a new one can be slow while it lasts.

## Supported versions

Fixes go into the newest release only.
