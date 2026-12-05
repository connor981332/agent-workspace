package policy

import (
	"github.com/connor981332/agent-workspace/internal/shell"
	"strconv"
	"strings"
)

// HousekeepingOperation is the single operation classifier shared by hooks and commands. Unknown
// flags never acquire authority; retry IDs require the journal's original ordinary operation.
func HousekeepingOperation(command string, args []string, retries map[int]string) bool {
	switch command {
	case "park", "unpark":
		targets := 0
		for _, a := range args {
			if a == "--json" || a == "--json=true" || a == "--json=false" {
				continue
			}
			if strings.HasPrefix(a, "-") {
				return false
			}
			targets++
		}
		return targets <= 1
	case "archives":
		files, restore := false, false
		for i := 0; i < len(args); i++ {
			a := args[i]
			switch {
			case a == "--files" || a == "--files=true":
				files = true
			case a == "--json" || a == "--json=true":
			case a == "--restore":
				i++
				if i >= len(args) {
					return false
				}
				restore = args[i] != ""
			case strings.HasPrefix(a, "--restore="):
				restore = strings.TrimPrefix(a, "--restore=") != ""
			default:
				return false
			}
		}
		return files && restore
	case "sweep":
		for i := 0; i < len(args); i++ {
			a := args[i]
			switch {
			case a == "--apply" || a == "--apply=true" || a == "--json" || a == "--json=true" || a == "--refresh" || a == "--refresh=true":
			case a == "--clean-ignored" || a == "--check" || a == "--project" || a == "--path":
				i++
				if i >= len(args) || strings.HasPrefix(args[i], "-") {
					return false
				}
			case strings.HasPrefix(a, "--clean-ignored=") || strings.HasPrefix(a, "--check=") || strings.HasPrefix(a, "--project=") || strings.HasPrefix(a, "--path="):
				if strings.HasSuffix(a, "=") {
					return false
				}
			case a == "--retry" || strings.HasPrefix(a, "--retry="):
				val := strings.TrimPrefix(a, "--retry=")
				if a == "--retry" {
					i++
					if i >= len(args) {
						return false
					}
					val = args[i]
				}
				id, err := strconv.Atoi(val)
				if err != nil || (retries[id] != "recycle" && retries[id] != "destroy") {
					return false
				}
			case strings.HasPrefix(a, "-"):
				return false
			}
		}
		return true
	}
	return false
}

// A new housekeeping grant always goes through the human, including in a pair session.
func housekeepingGrantRule(s Scope, c shell.Command) Decision {
	if !isAW(c) {
		return allow()
	}
	sub, rest := subcommand(c.Args[1:])
	if sub != "delegate" {
		return allow()
	}
	words := wordTexts(rest)
	for i, a := range words {
		if a == "--scope=housekeeping" || a == "--scope" && i+1 < len(words) && words[i+1] == "housekeeping" {
			return ownerOnlyRule(s, c)
		}
	}
	return allow()
}
