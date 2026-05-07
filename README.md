# 🎬 CinePilot

> Your Letterboxd watchlist, automatically downloaded. Zero interaction needed.

CinePilot is a lightweight, background daemon that monitors your Letterboxd watchlist. When you add a new movie to your watchlist, CinePilot automatically finds the best torrent for it via Jackett, sends it to qBittorrent, and cleans it up after you've watched it.

Built with Go, it's fast, memory-efficient, and optimized specifically for running quietly on laptops and personal computers.

## ✨ Features

- **Hands-free:** Just add a movie to your Letterboxd watchlist on your phone. It'll be waiting for you on your computer.
- **Smart Resolution:** Uses Jackett to search your preferred trackers, prioritizing specific qualities (e.g. 1080p, 4K) and healthy seed counts.
- **Laptop Optimized:** Polling and cleanup schedules are designed not to drain battery or fight for resources while you're working.
- **Self-Cleaning:** Automatically deletes movies from your disk a few days after you mark them as "Watched" on Letterboxd, keeping your hard drive from filling up.

---

## 🚀 Setup: Once and For All

To get the full pipeline working, you need three things running:
1. **Jackett** (to find torrents)
2. **qBittorrent** (to download them)
3. **CinePilot** (the daemon that connects Letterboxd to the above)

We've made this incredibly simple with Docker.

### Step 1: Start Jackett and qBittorrent

You have two choices for running these dependencies:

**Choice A: The Docker Method (Headless/Background)**
If you don't already have them installed, use the included Docker Compose file to start both services seamlessly in the background.
```bash
# From the CinePilot directory
docker compose up -d
```
* **Jackett** is now running at `http://localhost:9117`
* **qBittorrent** is now running at `http://localhost:8080` (Username: `admin`, Password: `adminadmin`)

**Choice B: The Desktop App Method (Native)**
If you already use the native desktop apps for qBittorrent and Jackett, you don't need Docker! 
Just make sure qBittorrent is configured to run silently in the background:
1. Open your native qBittorrent app.
2. Go to **Tools** → **Preferences** → **Behavior**.
3. Check **"Start qBittorrent minimized"**, **"Minimize to notification area"**, and **"Close to notification area"**.
4. Add qBittorrent to your Desktop Environment's Autostart / Startup Applications list.

**Important (Both Choices):** Open Jackett at `http://localhost:9117`, add your preferred indexers (e.g. 1337x, YTS), and copy your **API Key** from the top right corner.

### Step 2: Install CinePilot

Build the application using Go:

```bash
go build -o cinepilot ./cmd/cinepilot/
```

Run it once to automatically generate your configuration file:
```bash
./cinepilot start
```
*It will print a welcome message and tell you that `~/.config/cinepilot/config.toml` has been created.*

### Step 3: Configure CinePilot

Open the generated config file in your favorite editor (e.g., `nano ~/.config/cinepilot/config.toml`) and fill in:
1. Your Letterboxd `username`.
2. Your Jackett `jackett_api_key`.
3. (Optional) Tweak your `movies_dir` or preferred qualities.

### Step 4: Baseline Your Existing Watchlist

If you already have 500 movies in your Letterboxd watchlist, you probably don't want them *all* to download right now. 

Run the bootstrap command to mark your current watchlist as "existing". CinePilot will ignore them and only download **new** movies you add going forward:

```bash
./cinepilot bootstrap
```

### Step 5: Run Automatically in the Background

You don't want to leave a terminal window open forever. Install CinePilot as a background service that automatically starts when you log into your computer:

```bash
# 1. Move the binary to a safe place in your PATH
sudo mv cinepilot /usr/local/bin/

# 2. Install the systemd user service
mkdir -p ~/.config/systemd/user
cp cinepilot.service ~/.config/systemd/user/
systemctl --user daemon-reload

# 3. Enable and start it!
systemctl --user enable --now cinepilot.service
```

That's it! 🎉 You never have to touch it again.

---

## 🛠️ Usage & Commands

CinePilot comes with a beautiful CLI if you ever want to check on what it's doing.

```bash
# Check the status of current downloads
cinepilot status

# List everything CinePilot is tracking
cinepilot list

# Force a poll right now (great for testing!)
cinepilot poll --debug

# Untrack a movie completely (useful if a movie gets "stuck" as existing)
cinepilot forget "Movie Title"
```

### Checking Logs
If you want to see what CinePilot is doing in the background:
```bash
journalctl --user -u cinepilot -f
```

## 🧹 How Cleanup Works

CinePilot automatically runs a cleanup routine every evening (default 8 PM). It looks at your tracked movies:
1. If you logged/marked the movie as **Watched** on Letterboxd, it will delete the video file from your computer **14 days** later.
2. If a movie has been sitting downloaded for **90 days** and you haven't watched it, it gets deleted to free up space.

*(You can change these timeframes in `config.toml` or test what will be deleted safely by running `cinepilot cleanup --dry-run`).*
