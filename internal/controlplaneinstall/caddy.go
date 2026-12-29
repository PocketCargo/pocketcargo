package controlplaneinstall

import "strings"

const (
	caddyBeginMarker = "# BEGIN PocketCargo (managed by installer)"
	caddyEndMarker   = "# END PocketCargo (managed by installer)"
	caddyImportLine  = "import /etc/caddy/pocketcargo.caddy"
)

func managedCaddyBlock() string {
	return caddyBeginMarker + "\n" + caddyImportLine + "\n" + caddyEndMarker
}

func findManagedBlockLines(lines []string) (start, end int, ok bool) {
	start = -1
	for index, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if start < 0 {
			if trimmed == caddyBeginMarker {
				start = index
			}
			continue
		}
		if trimmed == caddyEndMarker {
			return start, index, true
		}
	}
	return 0, 0, false
}

func caddyfileHasManagedBlock(content string) bool {
	_, _, ok := findManagedBlockLines(strings.SplitAfter(content, "\n"))
	return ok
}

func caddyfileWithManagedBlock(existing string) string {
	lines := strings.SplitAfter(existing, "\n")
	if start, end, ok := findManagedBlockLines(lines); ok {
		return strings.Join(lines[:start], "") + managedCaddyBlock() + "\n" + strings.Join(lines[end+1:], "")
	}
	trimmed := strings.TrimRight(existing, "\n")
	if trimmed == "" {
		return managedCaddyBlock() + "\n"
	}
	return trimmed + "\n\n" + managedCaddyBlock() + "\n"
}

func caddyfileWithoutManagedBlock(existing string) (string, bool) {
	lines := strings.SplitAfter(existing, "\n")
	start, end, ok := findManagedBlockLines(lines)
	if !ok {
		return existing, false
	}
	remaining := strings.Join(lines[:start], "") + strings.Join(lines[end+1:], "")
	remaining = strings.TrimLeft(remaining, "\n")
	if strings.TrimSpace(remaining) == "" {
		return "", true
	}
	if !strings.HasSuffix(remaining, "\n") {
		remaining += "\n"
	}
	return remaining, true
}

// caddyfileHasActiveContent reports whether the Caddyfile contains content
// outside a managed block that could configure Caddy sites. Global options
// blocks and named snippets are ignored.
func caddyfileHasActiveContent(content string) bool {
	lines := strings.Split(content, "\n")
	for index := 0; index < len(lines); index++ {
		line := strings.TrimSpace(lines[index])
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "{") || strings.HasPrefix(line, "(") {
			depth := strings.Count(line, "{") - strings.Count(line, "}")
			for depth > 0 && index+1 < len(lines) {
				index++
				inner := strings.TrimSpace(lines[index])
				if inner == "" || strings.HasPrefix(inner, "#") {
					continue
				}
				depth += strings.Count(inner, "{") - strings.Count(inner, "}")
			}
			continue
		}
		return true
	}
	return false
}

// isDefaultCaddyfile recognizes the placeholder site installed by the Debian/Ubuntu
// Caddy package so a fresh VPS can be configured without colliding with :80.
// Commented package examples are ignored.
func isDefaultCaddyfile(content string) bool {
	var active []string
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		active = append(active, line)
	}
	if len(active) == 0 {
		return strings.TrimSpace(content) == "" || strings.Contains(content, "/usr/share/caddy")
	}
	hasRoot := false
	for _, line := range active {
		switch line {
		case ":80 {", "}", "root * /usr/share/caddy", "file_server", "encode gzip":
			if line == "root * /usr/share/caddy" {
				hasRoot = true
			}
		default:
			return false
		}
	}
	return hasRoot
}
