# whyslow

**A terminal tool that tells you, in plain words, why your Linux computer is slow.**

[![CI](https://github.com/linuxnoobplayer/whyslow/actions/workflows/ci.yml/badge.svg)](https://github.com/linuxnoobplayer/whyslow/actions/workflows/ci.yml)

Tools like `top` and `htop` show you a wall of numbers and leave the thinking to you.
`whyslow` does the thinking for you and says the answer in plain words.

Here is `whyslow --live` catching a real problem on a laptop with Chromium open:

![whyslow --live showing that memory is getting full, which program is using it, and what to do about it](docs/live.png)

The normal check works the same way. It reads the same numbers, works out what they mean, and answers like a person would:

```
whyslow · watched for 2s

  ● Your memory is almost full (7.5 GB of 8.0 GB in use)
    Google Chrome is using 3.1 GB (39% of all your memory), spread over 24
    processes (roughly 17 tabs).
    Next biggest: VS Code (1.2 GB), Slack (614 MB).
    → What to do: Close tabs you aren't using, or quit and reopen Google Chrome.
                  Browsers hold on to more and more memory the longer they stay
                  open.

Want every number? Run `whyslow --details`.
```

When nothing is wrong, it stays short:

```
whyslow · watched for 2s

  ✓ Everything looks normal
    Memory 8.3 GB of 14.9 GB used · Processor 2% busy · Disk fine · 49°C
    141.7 GB free

Still feels slow? Run `whyslow --live`, then use your computer as normal.
```

It is a single file with no dependencies, so it runs on any Linux machine.

## What it checks

| Check | What it looks for | What it can tell you |
|---|---|---|
| Memory | How much is free, swap use, and "memory pressure" | Which program is using it, and that the disk is being used as slow backup memory |
| Processor | How busy all cores are | Which program is hogging it, or that the load is spread over many |
| Disk speed | Time the processor spends waiting on the disk | Which program is hammering the disk, and whether you have a spinning hard drive |
| Processor speed | Whether the processor is being held back (heat, power-saver mode, battery) | That your laptop is slowing itself on purpose, even if no program is to blame |
| Temperature | The hottest sensor | That the laptop may be running hot |
| Disk space | Free space on `/` and `/home` | That a nearly full disk is slowing things down |
| Uptime | Days since the last restart | A gentle nudge to restart |
| Heads-up | Unusual things that aren't a problem yet | Many browser tabs, developer tools holding memory while idle, servers left running for days (see below) |

It also knows some programs by name. Chrome's 24 processes become "Google Chrome", `node server.js`
becomes "server.js (Node.js)", and background jobs such as file indexers and updaters come with an
explanation ("this is Linux indexing your files and will finish by itself") instead of "close it".

## Install

Pick **one** of the two ways below.

### Option A: download it (easiest, nothing else needed)

1. Open a terminal, then go to the [Releases page](https://github.com/linuxnoobplayer/whyslow/releases)
   and download the file for your computer:
   - `whyslow-linux-amd64`: most laptops and PCs (Intel or AMD)
   - `whyslow-linux-arm64`: ARM machines, such as a Raspberry Pi

   Not sure which? Run `uname -m` in a terminal. `x86_64` means amd64, `aarch64` means arm64.
2. Install it for your whole computer (it asks for your password):

```sh
cd ~/Downloads
sudo install -m 755 whyslow-linux-amd64 /usr/local/bin/whyslow
```

3. Run it from anywhere: `whyslow`

Putting it in `/usr/local/bin` means it works in every terminal straight away, with no PATH setup, and
`sudo whyslow` works too.

**No admin rights?** Install it just for you instead (but see the note below about `sudo`):

```sh
cd ~/Downloads
chmod +x whyslow-linux-amd64
mkdir -p ~/.local/bin
mv whyslow-linux-amd64 ~/.local/bin/whyslow
```

### Option B: build it from the source code

Building needs the **Go** programming language (version 1.21 or newer) and `make`. If you see
`go: No such file or directory` or `Error 127`, Go isn't installed yet.

```sh
# 1. Install Go and make (pick your system):
sudo dnf install golang make        # Fedora
sudo apt install golang make        # Ubuntu / Debian
sudo pacman -S go make              # Arch

# 2. Get the code and build it:
git clone https://github.com/linuxnoobplayer/whyslow
cd whyslow
make install                        # builds it and copies it to ~/.local/bin (just for you)
# or: make install-system           # copies it to /usr/local/bin (everyone; asks for your password)
```

### If it says `whyslow: command not found`

Your terminal isn't looking in `~/.local/bin`. Add it, then open a new terminal:

```sh
echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.bashrc    # use ~/.zshrc if you use zsh
```

Or skip all that and run it straight from where it is: `~/.local/bin/whyslow`.

### `sudo whyslow` says `command not found`

`sudo` only looks in a few system folders, and `~/.local/bin` isn't one of them. Either give `sudo` the
full path (`sudo ~/.local/bin/whyslow`), or install it system-wide as in Option A
(`/usr/local/bin`), after which `sudo whyslow` just works. When whyslow suggests a `sudo` command, it
prints one that works for wherever it is installed.

## Use

```sh
whyslow              # check once (about 2 seconds): the cause, or "everything looks normal"
whyslow --live       # live screen with an animated spinner, meters and tiny graphs (Ctrl+C to quit)
whyslow --details    # every number, plus the programs using the most of each resource
whyslow --fix        # offer to close the program causing the slowness (always asks first)
whyslow --notify     # watch quietly and show a desktop notification when something slows you down
whyslow --json       # machine-readable output, for scripts
sudo whyslow         # also see which system services are using the disk (see Install if this says "command not found")
```

Other options: `--top N` (rows per table), `--sample SECONDS`, `--every SECONDS` (time between checks in `--notify` mode), `--no-color` (the `NO_COLOR`
variable also works). `--watch` still works as another name for `--live`.
It falls back to plain ASCII on terminals that can't show symbols like `●` and `✓`.

## Heads-up hints

Even when nothing is wrong, whyslow can point out things that are worth knowing before they become a
problem. They appear in a quiet style, never as a warning, and only two at a time, so a normal day
stays quiet:

```
  ✓ Everything looks normal
    Memory 8.3 GB of 14.9 GB used · Processor 2% busy · Disk fine · 49°C

Heads-up
  • Chromium has about 30 tabs open (2.9 GB).
    Fine for now, but every open tab uses memory, and browsers hold on to more the longer
    they stay open. Closing tabs you're done with keeps things fast.
```

What it can point out:

- **Many browser tabs** (25 or more).
- **Developer tools holding memory while idle**, such as the Gradle daemon or Ollama with a model loaded,
  with the right command to free it.
- **One program using a big share of your memory**, even though nothing is slow yet.
- **Scripts or servers left running** for more than a day while using a lot of memory.
- **Memory that no program accounts for**, such as shared memory or graphics memory, so the numbers add up.
- **Power-saver mode** being on, which holds the processor back.

`whyslow --details` lists every hint. Tab counts are an estimate, because browsers merge and put tabs to sleep.

## Get notified with `--notify`

```sh
whyslow --notify
```

It watches quietly and shows a desktop notification only when something starts slowing your computer
down, naming the cause and what to do. It says nothing while everything is fine, and the same problem
is announced at most once every 30 minutes. It needs `notify-send` for the pop-up (`libnotify` on
Fedora and Arch, `libnotify-bin` on Ubuntu). It is opt-in and runs in your terminal window, so it never
installs or starts anything by itself.

To start it when you log in on GNOME, KDE and most other desktops:

```sh
mkdir -p ~/.config/autostart
cat > ~/.config/autostart/whyslow-notify.desktop <<'EOF'
[Desktop Entry]
Type=Application
Name=whyslow notifications
Exec=whyslow --notify
EOF
```

If you installed whyslow in `~/.local/bin`, use the full path after `Exec=`. To stop it, delete that file.

## Fixing it with `--fix`

```sh
whyslow --fix
```

If one program is the cause, `--fix` offers to close it:

```
  I can ask Google Chrome to quit. That is 24 processes.
  It should free about 3.1 GB of memory.
  Anything you haven't saved in it may be lost.

Ask Google Chrome to quit? [y/N]
```

Closing programs is the riskiest thing a tool like this can do, so `--fix` is built to be careful:

- **It always asks, and the default is no.** Pressing Enter, or anything other than `y`, closes nothing.
- **It only ever offers one program:** the one named as the cause. It never closes things in bulk.
- **It refuses system programs.** The desktop, the display server, system updaters, file indexers and Linux
  itself are never offered.
- **It refuses other people's programs.** Anything owned by root or another user is left alone, and it
  won't run as root at all.
- **It refuses terminals and shells.** Closing your terminal would close your shell, so it never touches
  those, nor `ssh`, `tmux` and similar. It also refuses the program that `whyslow` is running inside.
- **It asks nicely first.** It sends a normal "please quit" request, so the program can save and shut
  down properly. Forcing it to stop is a second, separate question, asked only if the first didn't work.
- **It checks before it acts.** Process ids get reused, so it re-checks that each process is still the
  same program before sending anything.
- **It needs a real terminal.** With no terminal to ask you in (a script, a pipe), it does nothing.

Problems that aren't one program (a nearly full disk, a hot laptop) have nothing to close, so it just
repeats the advice.

## How it works

Linux publishes everything about the running system as files under `/proc` and `/sys`.
`whyslow` does three things:

1. **Collect** (`collect.go`, `names.go`): read those files twice, a couple of seconds apart, so it
   can measure *how much changed* (CPU and disk use are rates, not single numbers). Every process is
   grouped into its program. Memory uses PSS (a fair share of memory that processes share), so
   Chrome's processes aren't counted over and over.
2. **Judge** (`analyze.go`): turn the numbers into findings with a severity, a plain-words
   explanation, and advice. This part never touches the system, so it is fully unit tested with
   made-up computers.
3. **Show** (`render.go`, `main.go`): three screens (quick, live, details). Text wraps to your terminal
   width, and live mode redraws in place about ten times a second while checking in the background.

It uses only Go's standard library.

## License

MIT. See `LICENSE`.

## Tests

```sh
make test
```

The tests build pretend computers ("8 GB of memory, 0.4 GB free, Chrome using 3.1 GB") and check that
the right problem is named and the right program is blamed. They also cover the `/proc` parsers
and the terminal output.

## Limits

- Linux only (it reads `/proc`).
- It is a snapshot of a couple of seconds. If your computer is only slow in short bursts, use `--live`.
- Another user's processes can only be partly seen unless you run it with `sudo`.
- Thresholds (for example "memory is almost full below 8% free") are sensible defaults, not science.
  They are all in `analyze.go` and easy to change.
- Browser tab counts are a rough guess.
- Speed and power-mode checks only work on computers that report them. Many laptops do, but some
  (and most virtual machines) don't, and then those lines are simply left out.
- "Memory not tied to a program" is an estimate: shared and graphics memory can't be split up exactly.

## Ideas for later

- Remember past checks and say "this started 20 minutes ago".
- Per-program history in `--live` mode.
- Packages for Fedora, Arch and Ubuntu.
