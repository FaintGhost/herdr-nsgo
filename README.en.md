<p align="center">
  <img src="assets/Icon.png" alt="herdr-nsgo" width="112" height="112" />
</p>

<h1 align="center">herdr-nsgo</h1>

<p align="center"><a href="README.md">简体中文</a> · English</p>

<p align="center">
  Keep tabs on the AI sessions on your dev machines from your phone.<br>
  An open-source client for <a href="https://github.com/herdr-dev/herdr">herdr-core</a>, written in pure Go with NSGo. An Android package is published; iOS, macOS, Linux and Windows can be <a href="#build-from-source">built from source</a>.
</p>

<p align="center">
  <a href="https://faintghost.github.io/herdr-nsgo/en/"><b>Website and live demo</b></a>
</p>

<p align="center">
  <a href="https://github.com/FaintGhost/herdr-nsgo/releases/latest"><img src="https://img.shields.io/github/v/release/FaintGhost/herdr-nsgo?label=download&color=0d7a5f" alt="Download the latest release" /></a>
  <a href="https://github.com/FaintGhost/herdr-nsgo/actions/workflows/release.yml"><img src="https://github.com/FaintGhost/herdr-nsgo/actions/workflows/release.yml/badge.svg" alt="Build & Release" /></a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="site/img/desk-en-dark.webp">
    <img src="site/img/desk-en-light.webp" alt="Wide layout: the session list and pending requests on the left, a Claude Code conversation on the right" width="860">
  </picture>
</p>

herdr-nsgo connects to herdr-core on each of your machines and turns **Claude Code, Codex, Gemini (Antigravity) and Pi / OMP** sessions into conversations you can read. Approve permission requests with a tap, and switch to a real terminal when you need one.

## What it does

<table>
<tr>
<td width="33%" valign="top">
<picture><source media="(prefers-color-scheme: dark)" srcset="site/img/chat-en-dark.webp"><img src="site/img/chat-en-light.webp" alt="Chat screen"></picture>
<p><b>A clear conversation</b><br>Replies, reasoning, the files that were read and the changes made are laid out step by step. Send messages, switch the model and reasoning effort, with /commands and images. Flip between chat and a real terminal in one tap.</p>
</td>
<td width="33%" valign="top">
<picture><source media="(prefers-color-scheme: dark)" srcset="site/img/inbox-en-dark.webp"><img src="site/img/inbox-en-light.webp" alt="Inbox"></picture>
<p><b>Everything waiting on you, in one place</b><br>Permission requests, questions for you, sessions that hit an error and tasks that just finished all land in the inbox. You can allow or deny a permission request right there, and the app checks it is still pending before it answers.</p>
</td>
<td width="33%" valign="top">
<picture><source media="(prefers-color-scheme: dark)" srcset="site/img/home-en-dark.webp"><img src="site/img/home-en-light.webp" alt="Home screen"></picture>
<p><b>Several machines, one list</b><br>Connect several machines at once. The same machine never shows up twice, and connections go direct when they can. Sessions are shared with Herdr on the desktop, and sub-terminals sit under their main session.</p>
</td>
</tr>
</table>

- **Fast on a weak signal**: the remote side compresses before sending, and opening a Claude Code conversation takes one round trip (both need `python3` on the remote machine; without it the app connects the usual way). It reconnects by itself after a drop.
- **Four themes**: each comes in light and dark and can follow the system. There are also four terminal color schemes and several monospace fonts.
- **Secure connections**: connects over SSH. The app makes an ed25519 key and keeps it in the system keystore (on a system without one it falls back to an encrypted local file, and Settings says so). The first connection to a host shows its fingerprint and waits for you to confirm it before connecting and remembering it; a connection test shows the fingerprint too.
- **Automatic updates**: the Android app checks for updates in the app. Packages are signature-checked, and your settings are kept.

## Get started

1. **Run herdr-core on your machine**: install [herdr](https://github.com/herdr-dev/herdr), keep `hc` running in the background, and make sure your phone can reach this machine over SSH through Tailscale or your local network.
2. **Authorize the app's key**: copy the `authorized_keys` command the app gives you and run it in a terminal on your machine, and you won't need a password again. You can also just enter the SSH password.
3. **Add the address and start**: enter the host address to see every session on that machine. You can add several machines.

If it won't connect, the app's setup page has a troubleshooting checklist: check that the network is reachable, that SSH is on, and that `hc` is on the `PATH` of a non-interactive SSH session.

## Download

- **Android**: download `herdr-nsgo-*-android-arm64.apk` from the [releases page](https://github.com/FaintGhost/herdr-nsgo/releases/latest). After that, Settings → Check for updates upgrades it in place.
- **iOS, macOS, Linux and Windows**: no packages are published yet. Build from source, see below.

## Build from source

Uses Go 1.27.5 and NSGo v0.6.0.

```sh
go tool nsgo dev                                          # desktop preview with hot reload
go tool nsgo build -target android_arm64 -output dist     # Android, no Android SDK or Gradle needed
go tool nsgo build -target macos_arm64 -output dist       # macOS
go test -race ./...                                       # all tests
```

For other platforms, change `-target`, for example `ios`, `linux_x64` or `windows_x64`.

## Docs

- [Website](https://faintghost.github.io/herdr-nsgo/en/): what it does, with a phone demo you can tap.
- [docs/development.md](docs/development.md): tests, message delivery regression checks, the release process, the website and the code layout (in Chinese).
- [docs/multiplexer-sessions.md](docs/multiplexer-sessions.md): how attaching to tmux and Zellij sessions behaves (in Chinese).
- [docs/agent-tui-contract.md](docs/agent-tui-contract.md): the on-screen text and keys of each agent's terminal UI that the app relies on, to check after an agent updates (in Chinese).
- [DESIGN.md](DESIGN.md): the design system: colors, layout and component rules.

## License

Open source under the [MIT License](LICENSE). The framework, libraries, icons and fonts it uses keep their own licences; see [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
