# <img src="docs/icon.svg" width="28" height="28" alt=""> copycat

Your server in a browser tab, over SSH: files, editor, terminal, processes,
services, Docker containers and storage. One program on your computer, nothing
to install on the server.

![A tour of copycat: uploading files, editing a page, the terminal, stopping a process, reading why a service failed, a shell in a container, and finding a 52 GB log](docs/showcase.gif)

> **Early software, made by one person.** copycat can do anything your SSH user
> can do, so try it first on a server you can afford to break. Sharing links is
> experimental.

## Why

- **See the server** instead of remembering commands, with a real terminal
  beside it when you want one.
- **Works with the SSH you have:** keys, `~/.ssh/config`, jump hosts and 2FA.
- **Show it to someone for a limited time** with a view-only link, without a
  tunnel service.

## Install

    curl -fsSL https://jootd.github.io/copycat-site/install.sh | sh

This puts copycat in `~/.local/bin`, without `sudo`. You can also
[read the script](https://jootd.github.io/copycat-site/install.sh) first, or
download a file from the
[releases](https://github.com/jootd/copycat/releases/latest).

It runs on macOS and Linux and needs `ssh`. The server needs SFTP, which is
normally on. There is no Windows version.

To build it yourself with Go:

    go build -trimpath -ldflags="-s -w" -o copycat ./cmd/copycat

## Use

    copycat user@host                                 # your home folder
    copycat -p 2222 user@host:/var/www                # another port and folder
    copycat -share 1h user@host:/var/www              # also a view-only link

Your browser opens by itself. Press Ctrl-C in the terminal to stop.
`copycat -h` lists all options.

## Updates

    copycat -update

copycat tells you when there is a new version, and installs it only when you run
this command. To find out, it asks GitHub at most once a day and sends nothing
about you or your servers. Set `COPYCAT_NO_UPDATE_CHECK=1` to turn that off.

## How it works

    your browser ──► copycat ──── SSH ────► your server
                        ▲                        │
                        └──── SSH tunnel ◄── port 443 ◄── visitors (only while sharing)

copycat opens one SSH connection and serves a web page on your computer only.
Files go over SFTP, terminals are SSH shells, and processes, services and
containers come from standard Linux and `docker` commands. The Containers tab
appears if your user can use Docker, directly or with `sudo` without a password.

The Storage tab measures what fills the disks only when you click Scan. That can
take minutes on a large server, and app names are guesses from usual locations.

With `-share`, the server passes visitors through that SSH connection to
copycat, so your computer has to stay on. The traffic stays encrypted all the
way there, with a certificate from Let's Encrypt. The setup on the server is
temporary. It is removed when the time is up, when copycat closes, or within a
minute if copycat disappears.

## Before you share

- The server needs systemd, root or `sudo`, a public IPv4 address, and port 443
  free and open in its firewall.
- Visitors can only look, but they see everything in the folder, plus process
  commands and logs, which can contain passwords.
- To let someone work on the server, give them their own user and SSH key.
- Let's Encrypt lists the server's address publicly, but not the link.

## Code

| Path | Purpose |
| --- | --- |
| `cmd/copycat` | Command line; puts the parts together |
| `remote` | SSH |
| `server` | Web server, login, visitors' entrance |
| `files`, `terminal`, `processes`, `services`, `containers`, `storage`, `settings` | Features, one module each |
| `share` | Creates and removes the shared link |
| `update` | Finds and installs new versions |
| `web` | The page and the bundled editor |
| `testserver` | A practice server in Docker; commands are in its Dockerfile |

To add a feature, implement `server.Module` and add it to the list in
`cmd/copycat/main.go`, and in `share.go` beside it if visitors may see it. Run
the tests with `go test ./...`.

## License

MIT, see `LICENSE`. xterm.js and CodeMirror are included under the same license,
with their texts in `web/static/vendor`.
