# Timewarp

## TL;DR

**Timewarp helps you fill out your timesheets without having to keep track yourself.**

It runs quietly on your Windows PC and watches which window is in front. It notes the app name and window title (like `25-125_SLD-E101.dwg - AutoCAD`) and saves it to a local SQLite database on your computer. Timewarp itself does not upload anything, and **you control the data**. It leaves your machine only if you sync the folder (e.g. via OneDrive) or ask an AI app about it: the app then sends the window titles, project numbers and times it reads to its AI provider. If your window titles contain confidential client names, check that provider's data policy first. This is not a corporate monitoring tool. It's a personal utility that works for you.

When it's time to fill out your timecard, you open your AI assistant and ask in plain English:

> *"What did I work on this week?"*

It reads your local data and tells you: "You spent 4 hours in AutoCAD on project 25-125, 1 hour in a design review meeting, 30 minutes on emails..." You copy that into your timesheet. Done.

**How it works under the hood:** Every second, Timewarp checks which window is active using the Windows API. It groups those seconds into sessions, one per document (ignoring brief alt-tabs), works out the project from the title when possible, and stores everything in a local SQLite database. Your AI assistant accesses this database through a local [MCP](https://modelcontextprotocol.io/) connection, the same way it accesses files on your computer, and can answer questions about your work history.

**Compatible with any MCP-enabled AI app**, including Claude Desktop, ChatGPT Desktop, and others that support the Model Context Protocol.

---

## Architecture

![Timewarp Architecture](diagram.jpg)

> **The database stays on your machine.** The MCP server is a local process that talks to your AI app over stdin/stdout. It opens no network ports. What it returns becomes part of your AI conversation, so it goes to your AI provider like anything else you type there.

---

## Installation

### Step 1: Download and run

Download `timewarp.exe` from the [latest release](https://github.com/vinistoisr/timewarp/releases/latest), put it somewhere permanent (e.g. `C:\Tools\Timewarp\timewarp.exe`), and double-click it.

### Step 2: First-run setup

On the first launch, Timewarp walks you through setup automatically:

1. **Choose a data folder.** A dialog explains your options and opens a folder picker. Pick a folder inside OneDrive if you use multiple computers (each PC saves its own file, no sync conflicts), or any local folder if you only use one machine.
2. **List your projects.** Optional. Timewarp opens a text file where you name your projects (see [Your projects](#your-projects)).
3. **Run automatically.** Timewarp asks if you want it to run automatically. If you click Yes, it runs `timewarp.exe -install` for your account: it creates a startup task, adds hooks to Claude Code's settings and registers its MCP server with Claude Code (see below). No administrator rights are needed, and `timewarp.exe -uninstall` undoes it.

After setup, a small purple clock icon appears in your system tray. Timewarp is now tracking.

### Install on a PC from the command line

1. Build: `go build -ldflags "-H=windowsgui" -o timewarp.exe .` (Go 1.24 or newer). The `-H=windowsgui` flag matters: without it every Claude Code hook call opens a console window.
2. Install for your account (no administrator rights needed):
   `timewarp.exe -install -dbpath "C:\Users\<you>\OneDrive - <org>\Timewarp Db"`
   This creates the scheduled task `Timewarp-<username>`, which starts Timewarp at logon and restarts it within 5 minutes if it stops, adds the Claude Code hooks to `%USERPROFILE%\.claude\settings.json` (a backup is saved as `settings.json.timewarp-bak`), and registers the `timewarp` MCP server with Claude Code at user scope (`claude mcp add -s user`). If `claude` is not on PATH, the command to run later is printed instead.
3. Import existing Claude Code sessions: `timewarp.exe -claudebackfill -dbpath "<same folder>"`
4. Restart open Claude Code sessions so they load the hooks and the MCP server.

The tracker starts within 5 minutes of install (or at next logon). In Task Manager you will see one `timewarp.exe` tracker plus one `timewarp.exe -mcp` per open Claude Code session; each MCP process exits when its session closes.

To use more than one PC, install on each with the same OneDrive `-dbpath`. Each PC writes its own `timewarp-<PC>.db` and the timesheet reads them all. One PC is enough.

To remove: `timewarp.exe -uninstall`. If an older install left a task named `Timewarp`, delete it from an administrator prompt with `schtasks /delete /tn Timewarp /f`.

### Your projects

Timewarp reads `timewarp-settings.txt` in your data folder to decide which project your time belongs to. To edit it, right-click the tray icon and choose **Projects and Settings...**

```
[options]
number format = P-####

[projects]
Acme Tower = acme, D:\Clients\Acme
Harbour Centre
```

- **Projects:** one per line, then `=` and the text that identifies it, separated by commas. Only the text after `=` is matched, so repeat the name there if it should match too. A name on its own line matches that name. Put quotes around text that contains a comma.
- **Matching:** whole words, in any mix of capitals, so `acme` does not match "Acmeology". If several projects match, the longest matching text wins.
- **Number format:** `#` is any digit. Any number in this format counts as a project, listed or not. Use one line per format.
- **Claude Code:** sessions are matched on your prompts, the working folder, the files used and the session title. File contents are ignored.
- **Mistakes:** if a line is wrong, reports stop and tell you which line. Recording continues.

Changes apply to window time already recorded. Claude Code sessions keep the projects they were recorded with. After you list a new project, run `timewarp.exe -claudebackfill` to look for it in the sessions Claude Code still has. If you rename a project, its earlier Claude Code time stays under the old name.

Timewarp v2.5.1 and older ignore this file, so update every PC that shares the folder.

With no settings file, Timewarp uses the Flow rules below. A new data folder gets a starter file on first run.

**Flow rules.** `preset = flow` finds `YY-NNN` project numbers, checks them against the folders `S:\PROJECT\<year>\<number> ...` and `S:\Proposals`, and bills proposals to Admin. Numbers with no folder go to Unassigned. Listed projects work alongside it. If the same layout is on another drive, add `project folder = ` and `proposal folder = ` lines. They must start with a drive letter; for a network path use the `-projectroot` and `-proposalroot` flags.

### Timesheets

`timewarp.exe -timesheet -from 2026-09-01 -to 2026-09-30 -dbpath "<folder>" [-csv sept.csv]`

Hours per billing code per day from every PC's database in the folder. Claude Code sessions are credited to the project they work on. A project counts whenever you or Claude were working on it; work on the same project at the same time counts once, work on different projects at the same time counts for each. Idle time of 10 minutes or more is excluded (`-idle` to change), except in a Teams or Zoom meeting window, which counts in full. Rows are rounded to 0.5 h. The same report is available to Claude through the `get_timesheet` MCP tool.

### Step 3: Connect to your AI app

Right-click the tray icon and click **Connect to Claude Desktop**. Timewarp automatically finds your Claude Desktop config file and adds itself. Restart Claude Desktop and you're done.

> **Using ChatGPT Desktop or another MCP-compatible app?** Click **Copy MCP Config** instead. This copies the JSON to your clipboard so you can paste it into your app's config file manually. The MCP server config looks like this:
>
> ```json
> {
>   "mcpServers": {
>     "timewarp": {
>       "command": "C:\\Tools\\Timewarp\\timewarp.exe",
>       "args": ["-mcp", "-dbpath", "C:\\Users\\You\\OneDrive\\TimewarpData"]
>     }
>   }
> }
> ```

Once connected, you can ask things like:

- *"What did I work on this week?"*
- *"How much time did I spend in AutoCAD?"*
- *"Break down my week by day for my timecard"*
- *"List my top apps this week"*

---

## What to Ask

Once Timewarp is running and connected, just ask in plain English. Here are some examples:

| What you want | What to type |
|---------------|-------------|
| Fill out your weekly timecard | *"Summarize my work this week for my timecard"* |
| Daily breakdown for QuickBooks Time | *"Break down my work by day this week, with hours per project"* |
| Check time on a specific project | *"How much time did I spend on project 25-125 this week?"* |
| See what you did on a specific day | *"What did I work on last Tuesday?"* |
| Find out where your time went | *"What were my top apps this week and how long did I use each?"* |
| Generate a timesheet narrative | *"Write a timesheet entry for this week, grouped by project number"* |
| Check meeting time | *"How many hours of meetings did I have this week?"* |
| Compare weeks | *"Compare my project time this week vs last week"* |
| Catch untracked time | *"I was on site Monday with no laptop. Can you show me Tuesday through Friday only?"* |

Your AI app will call the appropriate Timewarp tools automatically. You don't need to know the tool names or syntax. Just describe what you need.

---

## System Tray Menu

Right-click the tray icon to access these options:

| Menu Item | What it does |
|-----------|-------------|
| **Stop Tracking / Start Tracking** | Pause and resume tracking. The icon turns grey when paused. |
| **Inactivity Threshold** | How long you must be idle before an idle period is recorded (30s, 1m, 2m, 5m, 10m). Default: 1 minute. Hours leave out idle periods of 10 minutes or more; shorter ones still count as work. |
| **Enable Prometheus Endpoint** | Toggle the Prometheus metrics HTTP server on/off (off by default). |
| **Open DB Folder** | Opens your database folder in Explorer. |
| **Projects and Settings...** | Open the file that lists your projects (see [Your projects](#your-projects)). |
| **Set DB Folder...** | Pick a new folder for the database. Takes effect immediately and is remembered. Your settings are copied, and automatic start, Claude Code and Claude Desktop are updated if they were set up. Earlier data stays in the old folder. |
| **Connect to Claude Desktop** | Automatically adds Timewarp to Claude Desktop's config. Shows a checkmark when connected. |
| **Copy MCP Config** | Copies MCP server config JSON to your clipboard (for ChatGPT Desktop or other MCP apps). |
| **Quit** | Stops Timewarp. If it is set to run automatically, it starts again within 5 minutes; use **Stop Tracking** to pause it, or `-uninstall` to remove it. |

---

## MCP Tools

These are the tools your AI app can call to query your data:

| Tool | Description |
|------|-------------|
| `get_weekly_summary` | Attributed project time, unattributed app time, meetings, and inactivity for a week. |
| `get_daily_breakdown` | Same data broken down by local day, for filling out daily timecards or QuickBooks Time. |
| `get_focus_time` | Total focused minutes for a specific process across a date range. |
| `list_top_apps` | Top 10 processes by focused time for a week. |
| `get_timesheet` | Hours per billing code per day, rounded to 0.5 h (see [Timesheets](#timesheets)). |

Start and end dates are both included. Meetings are also part of project or app time, so do not add them again.

### Example: Weekly Summary

Ask: *"Summarize my work this week for my timecard"*

Your AI app calls `get_weekly_summary` and receives:

```json
{
  "week": "2026-03-02/2026-03-08",
  "machines": ["DESKTOP-VINC", "LAPTOP-VINC"],
  "attributed": [
    {
      "project_number": "25-125",
      "total_minutes": 252,
      "processes": ["acad.exe", "OUTLOOK.EXE", "Bluebeam Revu"],
      "sample_titles": ["25-125_SLD-E101.dwg - AutoCAD"]
    }
  ],
  "unattributed": [
    { "process": "chrome.exe", "total_minutes": 48, "sample_titles": ["..."] }
  ],
  "meetings": [
    { "subject": "25-019 Design Review", "total_minutes": 62, "sessions": 2 }
  ],
  "inactivity_minutes": 94
}
```

---

## How Sessions Work

Timewarp doesn't just record every second individually. It stitches activity into sessions:

- **Each document gets its own session.** Switching from one drawing or workbook to another in the same app starts a new session, so the time goes to the right project
- **Unsaved markers, unread counts, percentages and call timers** in a title do not start a new session
- **Dialogs** such as Plot or Save As count toward the document they belong to
- **Looking at another window for under 10 seconds** does not interrupt a session, and that window gets no session of its own
- **Open sessions are saved every 5 minutes**, so a shutdown loses at most the last few minutes
- **Projects** are recognised from window titles using your settings (e.g. `25-125` from `25-125_SLD-E101.dwg`)
- **Meetings** are detected from Teams and Zoom windows with "Meeting" in the title
- **Suppressed processes** like `mstsc.exe` (Remote Desktop), `LockApp.exe`, and `ShellExperienceHost.exe` are never recorded

---

## Command-line Flags

| Flag | Description | Default |
|------|-------------|---------|
| `-dbpath` | Directory for database files | The folder chosen at first run, else the directory of the executable |
| `-mcp` | Run as MCP stdio server (used by AI desktop apps) | `false` |
| `-install` | Create the startup task, add Claude Code hooks and register the MCP server | |
| `-uninstall` | Undo `-install` | |
| `-timesheet` | Print hours per billing code per day | |
| `-from`, `-to` | Timesheet dates, `YYYY-MM-DD`, both included | Monday this week, today |
| `-csv` | Also write the timesheet to this file | |
| `-idle` | Timesheet: idle minutes that count as time away | `10` |
| `-projectroot`, `-proposalroot` | Timesheet with Flow rules: project and proposal folders | From the settings, else `S:\PROJECT`, `S:\Proposals` |
| `-claudebackfill` | Import existing Claude Code sessions | |
| `-claudehook` | Used by the Claude Code hooks | |
| `-silent` | Run without system tray icon | `false` |
| `-inactivityThreshold` | Inactivity threshold in seconds | `60` |
| `-interface` | Address the Prometheus endpoint listens on. `0.0.0.0` lets other computers read it | `127.0.0.1` |
| `-port` | Prometheus metrics port | `9183` |
| `-private` | Replace window titles with process names in metrics | `false` |
| `-debug` | Print debug output to console | `false` |

---

## Prometheus Metrics (Optional)

Timewarp can expose a Prometheus endpoint for real-time dashboarding. It is **off by default**; enable it from the tray menu. It includes window titles, so by default only this PC can read it.

Endpoint: `http://localhost:9183/metrics`

| Metric | Type | Description |
|--------|------|-------------|
| `focused_window_pid` | Gauge | PID of the currently focused window |
| `focused_window_duration_seconds` | Counter | Total seconds focused per process |
| `focused_window_changes_total` | Counter | Number of focus changes |
| `focus_inactivity_seconds_total` | Counter | Total seconds of inactivity |
| `meeting_duration_seconds` | Counter | Seconds spent in meetings |

---

## Building from Source

```
git clone https://github.com/vinistoisr/timewarp.git
cd timewarp
go build -ldflags "-H=windowsgui" -o timewarp.exe .
```

Requires Go 1.24+.
