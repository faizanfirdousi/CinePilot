package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/term"
)

// ANSI color codes. Automatically stripped when stdout is not a terminal.
var (
	colorReset  = "\033[0m"
	colorBold   = "\033[1m"
	colorDim    = "\033[2m"
	colorRed    = "\033[31m"
	colorGreen  = "\033[32m"
	colorYellow = "\033[33m"
	colorBlue   = "\033[34m"
	colorPurple = "\033[35m"
	colorCyan   = "\033[36m"
	colorWhite  = "\033[97m"
)

func init() {
	// Disable colors if stdout is not a terminal (pipe, file redirect, CI, etc.)
	if !term.IsTerminal(int(os.Stdout.Fd())) {
		colorReset = ""
		colorBold = ""
		colorDim = ""
		colorRed = ""
		colorGreen = ""
		colorYellow = ""
		colorBlue = ""
		colorPurple = ""
		colorCyan = ""
		colorWhite = ""
	}
}

func c(color, text string) string { return color + text + colorReset }

// setHelpFunc registers a custom help renderer on the root command.
func setHelpFunc(root *cobra.Command) {
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		if cmd == root {
			fmt.Print(rootHelp(cmd))
		} else {
			fmt.Print(subHelp(cmd))
		}
	})
	// Also override usage to use our style.
	root.SetUsageFunc(func(cmd *cobra.Command) error {
		if cmd == root {
			fmt.Print(rootHelp(cmd))
		} else {
			fmt.Print(subHelp(cmd))
		}
		return nil
	})
}

func rootHelp(_ *cobra.Command) string {
	var b strings.Builder

	// ── Banner ──────────────────────────────────────────────────────────────
	b.WriteString("\n")
	b.WriteString(c(colorCyan, "  ╭──────────────────────────────────────────────────────╮") + "\n")
	b.WriteString(c(colorCyan, "  │") + "  " + c(colorBold+colorWhite, "🎬  cinepilot") + c(colorDim, "  ·  Letterboxd Watchlist Auto-Downloader  ") + c(colorCyan, "│") + "\n")
	b.WriteString(c(colorCyan, "  ╰──────────────────────────────────────────────────────╯") + "\n")
	b.WriteString("\n")
	b.WriteString(c(colorDim, "  Polls your Letterboxd watchlist and automatically downloads\n"))
	b.WriteString(c(colorDim, "  new movies via Jackett + qBittorrent.  Zero interaction needed.\n"))
	b.WriteString("\n")

	// ── Usage ───────────────────────────────────────────────────────────────
	b.WriteString(c(colorYellow, "  USAGE\n"))
	b.WriteString("    " + c(colorWhite, "cinepilot") + " " + c(colorCyan, "[command]") + " " + c(colorDim, "[flags]") + "\n")
	b.WriteString("\n")

	// ── Commands ─────────────────────────────────────────────────────────────
	b.WriteString(c(colorYellow, "  DAEMON\n"))
	cmds := [][]string{
		{"start", "Start the polling daemon"},
		{"stop", "Stop the running daemon"},
		{"poll", "Run one poll cycle now and exit  " + c(colorGreen, "(best for testing)")},
	}
	for _, row := range cmds {
		b.WriteString(fmt.Sprintf("    %-14s %s\n", c(colorCyan, row[0]), c(colorDim, row[1])))
	}
	b.WriteString("\n")

	b.WriteString(c(colorYellow, "  LIBRARY\n"))
	libCmds := [][]string{
		{"status", "Show currently downloading / queued movies"},
		{"list", "List every tracked movie with status"},
		{"watched", "Mark a movie as watched  " + c(colorPurple, "<title>")},
		{"retry", "Re-queue an unresolved movie  " + c(colorPurple, "<title>")},
		{"forget", "Untrack a movie completely  " + c(colorPurple, "<title>")},
	}
	for _, row := range libCmds {
		b.WriteString(fmt.Sprintf("    %-14s %s\n", c(colorCyan, row[0]), c(colorDim, row[1])))
	}
	b.WriteString("\n")

	b.WriteString(c(colorYellow, "  SETUP\n"))
	setupCmds := [][]string{
		{"bootstrap", "Mark all current watchlist movies as baseline  " + c(colorGreen, "(run once first)")},
		{"cleanup", "Manually run the cleanup cycle"},
		{"config", "Show config file path"},
		{"version", "Print version"},
	}
	for _, row := range setupCmds {
		b.WriteString(fmt.Sprintf("    %-14s %s\n", c(colorCyan, row[0]), c(colorDim, row[1])))
	}
	b.WriteString("\n")

	// ── Flags ────────────────────────────────────────────────────────────────
	b.WriteString(c(colorYellow, "  GLOBAL FLAGS\n"))
	b.WriteString(fmt.Sprintf("    %-14s %s\n", c(colorCyan, "-c, --config"), c(colorDim, "Path to config.toml  (default ~/.config/cinepilot/config.toml)")))
	b.WriteString(fmt.Sprintf("    %-14s %s\n", c(colorCyan, "-h, --help"), c(colorDim, "Show help for any command")))
	b.WriteString("\n")

	// ── Examples ─────────────────────────────────────────────────────────────
	b.WriteString(c(colorYellow, "  QUICK START\n"))
	examples := [][]string{
		{"cinepilot bootstrap", "Import existing watchlist as baseline (no downloads)"},
		{"cinepilot start", "Start the daemon (normal mode, every 30 min)"},
		{"cinepilot start --debug", "Start with verbose logging"},
		{"cinepilot poll --debug", "One-shot: detect + download anything new right now"},
		{"cinepilot status", "See what's downloading"},
		{"cinepilot watched \"Rashomon\"", "Mark as watched (triggers cleanup eligibility)"},
		{"cinepilot cleanup --dry-run", "Preview what files would be deleted"},
	}
	for _, ex := range examples {
		b.WriteString(fmt.Sprintf("    %s\n", c(colorGreen, "$ "+ex[0])))
		b.WriteString(fmt.Sprintf("      %s\n", c(colorDim, ex[1])))
	}
	b.WriteString("\n")

	// ── Tip ──────────────────────────────────────────────────────────────────
	b.WriteString(c(colorDim, "  ──────────────────────────────────────────────────────────\n"))
	b.WriteString("  " + c(colorDim, "Run ") + c(colorCyan, "cinepilot [command] --help") + c(colorDim, " for detailed flags on any command.\n"))
	b.WriteString("  " + c(colorDim, "Config: ") + c(colorWhite, "~/.config/cinepilot/config.toml") + "\n")
	b.WriteString("  " + c(colorDim, "Logs:   ") + c(colorWhite, "~/.config/cinepilot/cinepilot.log") + "\n")
	b.WriteString("\n")

	return b.String()
}

func subHelp(cmd *cobra.Command) string {
	var b strings.Builder

	b.WriteString("\n")
	b.WriteString(c(colorCyan, "  ╭────────────────────────────────╮") + "\n")
	b.WriteString(c(colorCyan, "  │") + "  " + c(colorBold+colorWhite, "cinepilot "+cmd.Name()) + strings.Repeat(" ", max(0, 28-len(cmd.Name()))) + c(colorCyan, " │") + "\n")
	b.WriteString(c(colorCyan, "  ╰────────────────────────────────╯") + "\n")
	b.WriteString("\n")

	if cmd.Long != "" {
		b.WriteString(c(colorDim, "  "+cmd.Long+"\n"))
	} else if cmd.Short != "" {
		b.WriteString(c(colorDim, "  "+cmd.Short+"\n"))
	}
	b.WriteString("\n")

	// Usage line
	b.WriteString(c(colorYellow, "  USAGE\n"))
	b.WriteString("    " + c(colorWhite, "cinepilot ") + c(colorCyan, cmd.Use) + "\n")
	b.WriteString("\n")

	// Flags
	flags := cmd.Flags()
	if flags.HasFlags() {
		b.WriteString(c(colorYellow, "  FLAGS\n"))
		flags.VisitAll(func(f *pflag.Flag) {
			if f.Hidden {
				return
			}
			short := ""
			if f.Shorthand != "" {
				short = "-" + f.Shorthand + ", "
			}
			name := fmt.Sprintf("%s--%s", short, f.Name)
			defVal := ""
			if f.DefValue != "" && f.DefValue != "false" {
				defVal = c(colorDim, "  (default: "+f.DefValue+")")
			}
			b.WriteString(fmt.Sprintf("    %-24s %s%s\n",
				c(colorCyan, name),
				c(colorDim, f.Usage),
				defVal,
			))
		})
		b.WriteString("\n")
	}

	// Example if present
	if cmd.Example != "" {
		b.WriteString(c(colorYellow, "  EXAMPLES\n"))
		for _, line := range strings.Split(strings.TrimSpace(cmd.Example), "\n") {
			b.WriteString("    " + c(colorGreen, line) + "\n")
		}
		b.WriteString("\n")
	}

	b.WriteString(c(colorDim, "  Run 'cinepilot --help' for all commands.\n"))
	b.WriteString("\n")

	return b.String()
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
