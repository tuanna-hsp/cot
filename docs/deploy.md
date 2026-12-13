# Run Cot on a Linux box and use it from your Mac

Cot runs on the Linux box. Your Mac opens it through your tailnet, in the desktop app or a browser. Nothing is open to the internet or the local network.

You need Ubuntu 24.04 or Debian 12 with root access, Git, Go 1.21 or later (it downloads the version Cot needs) and Node 22, and a Tailscale account whose tailnet your Mac is in.

## 1. Install Cot on the box

```bash
git clone https://github.com/tuanna-hsp/cot.git && cd cot
sudo scripts/host-setup/host-setup.sh 100GiB   # Incus, and a storage pool of this size
make web build
sudo make install
```

`make install` writes `/etc/cot/cotd.env` with you as the first admin. Open that file and add the name that Cot gets in your tailnet:

```bash
COT_FLAGS="--bootstrap-admin you:1000 --tailscale-hostname cot"
```

## 2. Join the tailnet

1. In the [DNS page](https://login.tailscale.com/admin/dns) of the Tailscale admin console, turn on MagicDNS and HTTPS certificates. Tailscale lists certificate names in a public log, so the name of your tailnet and `cot` become public. The address still works only inside the tailnet. Without HTTPS, Cot uses `http://cot`. Tailscale encrypts that too, but browsers then refuse notifications and copy buttons.
2. Start Cot and open the link it logs:

   ```bash
   sudo systemctl enable --now cotd
   sudo journalctl -u cotd -f | grep tailscale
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

Build the desktop app once, on the Mac, from the same repository. It needs [Rust](https://rustup.rs), Node 22 and Xcode's command line tools:

```bash
make desktop
open apps/desktop/src-tauri/target/release/bundle/macos   # drag Cot to Applications
```

Enter `cot` as the address. The app remembers it and connects by itself the next time. **Server > Change Server…** switches to another one, such as `http://localhost:7780` for Cot on the Mac itself. Turn on notifications in the menu under your name.

A browser works too, at `https://cot.<tailnet>.ts.net`.

Then make an environment and connect your credentials, as in the [README](../README.md#web-ui).

## 5. Open it on your phone

Install Tailscale on the phone and sign in with the same account (or one an admin added in step 3). Open `https://cot.<tailnet>.ts.net` in Safari or Chrome, then add it to the home screen: **Share → Add to Home Screen** on an iPhone, **⋮ → Add to home screen** (or **Install app**) on Android. It opens full screen, like an app.

Sessions keep running while the phone is away. When you open one, its whole thread loads, and you can answer a permission request, send a message or look at the changes. If Tailscale is off, the app says so instead of showing a browser error.

## Look after it

- **Upgrade:** `git pull && make web build && sudo make install && sudo systemctl daemon-reload && sudo systemctl restart cotd`. This keeps `/etc/cot/cotd.env`.
- **Back up** `/var/lib/cot` (database, credentials and the device's Tailscale key) and, in a different place, `/etc/cot/secrets.key`. Without that key, saved secrets cannot be read. Sessions and environments are in Incus and need a backup of their own.
- **Add a teammate:** `cot user add bob --tailscale-login bob@example.com`. A Unix account on the box is not needed.

## Add another machine

A runner is another Linux machine in your tailnet, such as one with a GPU or more memory. Environments made on it, and their sessions, run there.

1. On the runner, install Incus and Cot as in step 1 (you do not need to start `cotd` there), and join Tailscale with the system client (`tailscale up`).
2. On the box: Settings → Runners → **Add runner**, or `cot runner add gpu --users alice,bob`. Leave out `--users` to let everyone use it.
3. On the runner, within an hour, run the join command that Cot shows, then start the service:

   ```bash
   sudo cot-runner join --server https://cot.<tailnet>.ts.net --token <token> --listen "$(tailscale ip -4):7790"
   sudo systemctl enable --now cot-runner
   ```

4. Pick the runner under **Machine** when you make an environment, or use `cot environment create <name> --runner gpu`.

The runner listens only on its Tailscale address, and only `cotd`, with the secret it got when it joined, may call it. Your agent logins go to it while one of your sessions runs there, and come back when the session stops. `cot runner rm gpu` removes it. If the machine is gone and the runner is offline, that also makes Cot forget its environments and their sessions.

## When it does not work

| What you see | What to do |
| --- | --- |
| The app gets no answer | Check that Tailscale is connected on the Mac and shows `cot` as online. On the box, read `sudo journalctl -u cotd`. |
| "belongs to no active Cot user" | Run the `cot user set-tailscale` command that the page shows, with your user id. |
| "comes from the machine that runs Cot" | Every account on the box shares its Tailscale device, so Cot cannot tell them apart there. On the box itself, use `http://localhost:7780`. |
| "is tagged" | The device has a tag instead of a person. Use a device that is signed in as you. |
| A runner is offline | Settings → Runners shows why. On the runner, read `sudo journalctl -u cot-runner`. |
| The first page takes long | Tailscale gets the HTTPS certificate on the first visit. It can take a minute. |
