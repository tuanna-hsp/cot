# Run Cot on a Linux box and use it from your Mac

Cot runs on the Linux box. Your Mac opens it through your tailnet, in the desktop app or a browser. Nothing is open to the internet or the local network.

You need Ubuntu 24.04 or Debian 12 (or later) with root access, on x86-64 or ARM, and a Tailscale account whose tailnet your Mac is in.

## 1. Install Cot on the box

```bash
curl -fsSL https://github.com/tuanna-hsp/cot/releases/latest/download/install.sh | sudo bash -s -- --tailscale-hostname cot --pool-size 100GiB
```

This installs Incus with a storage pool of that size, installs Cot, and starts it. You become the first admin. `cot` is the name that Cot gets in your tailnet. Without the options, the installer asks for these instead. Its options are in `/etc/cot/cotd.env`.

To change a setting later, run the command again with only that option, such as `--tailscale-hostname box`, `--set tailscale-funnel`, `--pool-size 200GiB` (storage can grow, not shrink) or `--unset hooks-url`. Or run it without options and answer **y** to *Change its settings too?*

## 2. Join the tailnet

1. In the [DNS page](https://login.tailscale.com/admin/dns) of the Tailscale admin console, turn on MagicDNS and HTTPS certificates. Tailscale lists certificate names in a public log, so the name of your tailnet and `cot` become public. The address still works only inside the tailnet. Without HTTPS, Cot uses `http://cot`. Tailscale encrypts that too, but browsers then refuse notifications and copy buttons.
2. Open the link that Cot logs:

   ```bash
   sudo journalctl -u cotd | grep -m1 login.tailscale.com
   ```

3. Approve the device. In the [list of machines](https://login.tailscale.com/admin/machines), turn off key expiry for `cot`, or it leaves the tailnet after some months.

Cot joins as a device of its own, next to the box's own Tailscale if it has one.

## 3. Say who you are

Cot knows you by the login of your Tailscale account. On the box:

```bash
cot user set-tailscale you you@example.com
cot user ls
```

Use the login that the Tailscale admin console shows, such as `you@example.com` or `you@github`. Admins can also set it in Settings → Users. If it is wrong, the page that opens on your Mac names the login to use.

## 4. Open it on your Mac

Download `Cot-macos.zip` from the [latest release](https://github.com/tuanna-hsp/cot/releases/latest), unzip it and drag Cot to Applications. The app is not notarized by Apple, so macOS refuses it the first time. Allow it once:

```bash
xattr -dr com.apple.quarantine /Applications/Cot.app
```

To build it yourself instead, you need [Rust](https://rustup.rs), Node 22 and Xcode's command line tools: `make desktop`, then `open apps/desktop/src-tauri/target/release/bundle/macos`.

Enter `cot` as the address. The app remembers it and connects by itself the next time. **Server > Change Server…** switches to another one, such as `http://localhost:7780` for Cot on the Mac itself. Turn on notifications in the menu under your name.

A browser works too, at `https://cot.<tailnet>.ts.net` (or on the box itself at `http://localhost:7780`, or via `ssh -L 7780:127.0.0.1:7780 you@host`). Previews of web apps use ports 7801–7810 on the same address: with `ssh -L`, forward those too (`-L 7801:127.0.0.1:7801` and so on), or choose others with `--preview-ports`.

Then connect your credentials and optionally customize an environment:

- **Credentials:** open **Settings → Credentials** (or run `cot auth login claude` / `codex` / `antigravity` on the box) to sign in or add API keys and a fine-grained GitHub token (read/write **Contents** and **Pull requests**; optional read **Checks**). To try Cot without an AI account, pick the built-in **Echo** agent.
- **Environments:** every server starts with a `default` environment. Edit its setup/startup scripts or network allowlist in **Settings → Environments**, or via `cot environment create` / `set` / `egress` (keep secrets and logins out of the setup script—builds that leave credentials behind are refused).

## 5. Open it on your phone

Install Tailscale on the phone and sign in with the same account (or one an admin added in step 3). Open `https://cot.<tailnet>.ts.net` in Safari or Chrome, then add it to the home screen: **Share → Add to Home Screen** on an iPhone, **⋮ → Add to home screen** (or **Install app**) on Android. It opens full screen, like an app.

Sessions keep running while the phone is away. When you open one, its whole thread loads, and you can answer a permission request, send a message or look at the changes. If Tailscale is off, the app says so instead of showing a browser error.

## Look after it

- **Upgrade:** an admin sees new releases in Settings → General, under Version, and **Update** installs one on the machine that runs Cot and restarts it (its log: `journalctl -u cot-update-<version>`). Or run the install command again (`curl -fsSL https://github.com/tuanna-hsp/cot/releases/latest/download/install.sh | sudo bash`, with `-s -- --yes` to skip the question). It keeps `/etc/cot/cotd.env`, and on a runner its join. Upgrade the runners too, so that they run the same release as Cot. `cot version` and `cotd --version` say which one is installed; add `-s -- --version v0.1.0` for a given one.
- **Uninstall:** the same command with `-s -- --uninstall`. It keeps the data and the sandboxes.
- **Back up** `/var/lib/cot` (database, credentials and the device's Tailscale key) and, in a different place, `/etc/cot/secrets.key`. Without that key, saved secrets cannot be read. Sessions and environments are in Incus and need a backup of their own.
- **Add a teammate:** `cot user add bob --tailscale-login bob@example.com` (or `--unix-uid 1001` for a local account, or `--email bob@example.com` in cloud mode). A Unix account on the box is not needed for Tailscale or Google sign-in.
- **Build from source:** requires Go and Node 22+ on Linux:

  ```bash
  sudo scripts/host-setup/host-setup.sh   # Incus >= 6.0.7 (Zabbly), btrfs pool, nftables
  make web build && sudo make install     # installs binaries, systemd units, and /etc/cot/cotd.env
  sudo systemctl enable --now cotd
  ```

- **TLS-intercepting proxy:** pass `--trust-bundle /path/ca.pem` in `COT_FLAGS` so environments and sandboxes trust your CA.

## Start automations from GitHub or Slack

An automation can start when something happens on GitHub (a pull request, an issue, a comment, a push or a failed workflow run) or when someone mentions your Slack app. GitHub and Slack send these events to Cot over the internet, so Cot needs one address that they can reach. It serves only `/hooks/` there. The UI and the API stay inside the tailnet.

The simplest way is [Tailscale Funnel](https://tailscale.com/kb/1223/funnel):

1. In the [access controls](https://login.tailscale.com/admin/acls) of your tailnet, allow Funnel for `cot`:

   ```json
   "nodeAttrs": [{ "target": ["autogroup:member"], "attr": ["funnel"] }]
   ```

   HTTPS certificates must be on, as in step 2.
2. Add `--tailscale-funnel` to `COT_FLAGS` and restart cotd. It logs the address, `https://cot.<tailnet>.ts.net:8443/hooks/`.

If a proxy that you run already forwards a public address to the box, have it forward `/hooks/` to `http://127.0.0.1:7780/hooks/`, and start cotd with `--hooks-url https://that.address` instead.

Then make the automation: Automations → **New automation**, and under **Starts** pick GitHub or Slack. After you save it, its page shows the URL, and the secret too for GitHub. Each automation has its own URL.

- **GitHub:** add a webhook to the repository or organization with that URL and secret, content type `application/json`, and the events that the page lists. If the automation names no repository, each run works on the repository that sent the event, on the event's branch when there is one. Only people with a place in the repository (owners, members, collaborators) start runs. Comments and reviews start one only if they contain the phrase you set, such as `@cot`.
- **Slack:** [create a Slack app](https://api.slack.com/apps) for your workspace. Paste its signing secret and bot token into the automation and save. Then turn on Event Subscriptions with the URL and subscribe to `app_mention`. Give the bot the scopes `app_mentions:read` and `chat:write`. For a slash command too, add one with the same URL and the scope `commands`. List the people who may start runs: otherwise anyone in the workspace can, and the runs use your logins. Cot replies in the thread with a link to the session.

The event's details follow the task in the run's first message. GitHub and Slack sign each event, and Cot checks the signature. Cot starts nothing twice for one delivery, and no more than 20 runs an hour for one automation. A run is a normal session of yours, as for a schedule.

## Add another machine

A runner is another Linux machine, such as one with a GPU or more memory. Environments made on it, and their sessions, run there. The runner connects out to Cot, so it needs no open port, and it can be in another network than Cot.

1. If Cot is in your tailnet, join the runner to it with the system client (`tailscale up`).
2. On the box: Settings → Runners → **Add runner**, or `cot runner add gpu --users alice,bob`. Leave out `--users` to let everyone use it.
3. On the runner, within an hour, run the command that Cot shows. It installs Incus and the same release of Cot, joins, and starts the runner:

   ```bash
   curl -fsSL https://github.com/tuanna-hsp/cot/releases/latest/download/install.sh | sudo bash -s -- --runner --server https://cot.<tailnet>.ts.net --token <token>
   ```

Any environment can run on any runner. A runner builds an environment the first time a session needs it there.

The runner keeps one connection open to Cot, authenticated with the secret it got when it joined, and Cot sends its requests over it. A runner outside the tailnet needs an `https://` address of Cot. Your agent logins go to it while one of your sessions runs there, and come back when the session stops. `cot runner rm gpu` removes it. If the machine is gone and the runner is offline, that also makes Cot forget its environments and their sessions.

## Run Cot in a cloud, with runners at home

Cot can also run on a cloud machine, such as an AWS EC2 instance, without a tailnet. People open it at a public `https://` address and sign in with Google. Sessions run on your own machines, which connect out to it as runners. The cloud machine runs no sandboxes and needs no Incus. It keeps your agent logins encrypted, and gives them to a runner while one of your sessions runs there.

1. **Install Cot** on the cloud machine, without Incus:

   ```bash
   curl -fsSL https://github.com/tuanna-hsp/cot/releases/latest/download/install.sh | sudo bash -s -- --cloud
   ```

   Run without `--cloud`, it asks for the public address and the Google client of steps 2 and 3 too, and saves the client secret. You can also answer them later by running it again.

2. **Put a TLS proxy in front.** cotd serves plain HTTP on a local port, and the proxy serves `https://cot.example.com` and forwards everything to it. It must pass the `Host` header and allow WebSocket connections. With [Caddy](https://caddyserver.com), which gets the certificate itself:

   ```
   cot.example.com {
       reverse_proxy 127.0.0.1:7781
   }
   ```

   An AWS load balancer works too. Do not expose port 7781 itself.
3. **Make a Google sign-in client.** In the [Google Cloud console](https://console.cloud.google.com/apis/credentials), create an OAuth client ID of type *Web application*, with the redirect URI `https://cot.example.com/auth/google/callback`. Put its secret in a file that only root reads:

   ```bash
   sudo install -m 600 /dev/stdin /etc/cot/google-client-secret <<< 'GOCSPX-...'
   ```

4. **Give cotd these flags** in `/etc/cot/cotd.env`, and restart it with `sudo systemctl restart cotd`:

   ```bash
   COT_FLAGS="--bootstrap-admin you:1000 --no-local-runner --public-listen 127.0.0.1:7781 --public-url https://cot.example.com --google-client-id 1234-abc.apps.googleusercontent.com"
   ```

   Add `--google-domain example.com` to admit only accounts of your Google Workspace.
5. **Say which Google account is yours.** Over SSH on the cloud machine: `cot user set-email you you@example.com`. For teammates, an admin adds each one with their email: `cot user add bob --email bob@example.com`, or Settings → Users. No one can sign up alone.
6. **Add your machines as runners**, as in [Add another machine](#add-another-machine). The command that Cot shows has `--server https://cot.example.com`.

Open `https://cot.example.com` in a browser, or type it in the Mac app, and sign in with Google. The Mac app opens your browser for the sign-in and shows a code: check that the browser shows the same one before you confirm. A browser stays signed in for 30 days. Settings → General has **Sign out**. Changing or removing a user's Google account signs them out everywhere, and so does offboarding.

Events from GitHub and Slack reach Cot at the same address, under `/hooks/`.

## When it does not work

| What you see | What to do |
| --- | --- |
| The app gets no answer | Check that Tailscale is connected on the Mac and shows `cot` as online. On the box, read `sudo journalctl -u cotd`. |
| "belongs to no active Cot user" | Run the `cot user set-tailscale` command that the page shows, with your user id. |
| "comes from the machine that runs Cot" | Every account on the box shares its Tailscale device, so Cot cannot tell them apart there. On the box itself, use `http://localhost:7780`. |
| "is tagged" | The device has a tag instead of a person. Use a device that is signed in as you. |
| A runner is offline | Settings → Runners shows why. On the runner, read `sudo journalctl -u cot-runner`. Check that it runs the same release as Cot (`cot-runner version`). |
| The installer says the download does not match | The download was cut off or changed on the way. Run it again. |
| The first page takes long | Tailscale gets the HTTPS certificate on the first visit. It can take a minute. |
| "unknown host" on the public address | The proxy changes the `Host` header. Make it pass the header on, or make `--public-url` the address people open. |
| "This account is not a Cot user" | An admin must set that Google account on a user: `cot user set-email <user> <email>`. |
| Google says `redirect_uri_mismatch` | The client's redirect URI must be exactly `https://<your address>/auth/google/callback`. |
