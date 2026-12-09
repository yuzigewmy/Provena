package executor

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var safeParentEnvAllowlist = map[string]struct{}{
	"PATH":                   {},
	"PATHEXT":                {},
	"SYSTEMROOT":             {},
	"SYSTEMDRIVE":            {},
	"WINDIR":                 {},
	"COMSPEC":                {},
	"TEMP":                   {},
	"TMP":                    {},
	"TMPDIR":                 {},
	"HOME":                   {},
	"USERPROFILE":            {},
	"HOMEDRIVE":              {},
	"HOMEPATH":               {},
	"APPDATA":                {},
	"LOCALAPPDATA":           {},
	"PROGRAMDATA":            {},
	"PROGRAMFILES":           {},
	"PROGRAMFILES(X86)":      {},
	"COMMONPROGRAMFILES":     {},
	"COMMONPROGRAMFILES(X86)": {},
	"LANG":                   {},
	"LANGUAGE":               {},
	"LC_ALL":                 {},
	"LC_CTYPE":               {},
	"OS":                     {},
	"PROCESSOR_ARCHITECTURE": {},
	"USERNAME":               {},
	"USERDOMAIN":             {},
	"COMPUTERNAME":           {},
	"PUBLIC":                 {},
	"SSL_CERT_FILE":          {},
	"SSL_CERT_DIR":           {},
	"HTTP_PROXY":             {},
	"HTTPS_PROXY":            {},
	"NO_PROXY":               {},
	"http_proxy":             {},
	"https_proxy":            {},
	"no_proxy":               {},
}

var forbiddenEnvPrefixes = []string{
	"RESEARCH_",
	"PROVENA_",
	"ANTHROPIC_",
	"OPENAI_",
	"CLAUDE_",
	"CODEX_",
	"CC_SWITCH_",
	"CCSWITCH_",
	"GEMINI_",
	"GOOGLE_API_",
	"DEEPSEEK_",
	"ZHIPU_",
	"MINIMAX_",
	"MOONSHOT_",
	"AWS_",
	"GITHUB_",
	"GH_",
}

// SanitizedEnv builds a strict subprocess environment stripping all host secrets
// and forcing non-interactive terminal defaults (CI=1, TERM=dumb, NO_COLOR=1).
func SanitizedEnv(parent []string, extra map[string]string, prependPaths ...string) []string {
	merged := make(map[string]string, len(safeParentEnvAllowlist)+len(extra)+4)
	upperToKey := make(map[string]string, len(safeParentEnvAllowlist)+len(extra)+4)

	for _, entry := range parent {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || name == "" {
			continue
		}
		upper := strings.ToUpper(name)
		blocked := false
		for _, prefix := range forbiddenEnvPrefixes {
			if strings.HasPrefix(upper, prefix) {
				blocked = true
				break
			}
		}
		if blocked {
			continue
		}
		if _, allowed := safeParentEnvAllowlist[name]; !allowed {
			if _, allowedUpper := safeParentEnvAllowlist[upper]; !allowedUpper {
				continue
			}
		}
		merged[name] = value
		upperToKey[upper] = name
	}

	// Ensure loopback proxy traffic bypasses any corporate HTTP_PROXY.
	appendNoProxy := func(k string) {
		cur := strings.TrimSpace(merged[k])
		for _, item := range []string{"127.0.0.1", "localhost", "::1"} {
			if !strings.Contains(cur, item) {
				if cur == "" {
					cur = item
				} else {
					cur += "," + item
				}
			}
		}
		merged[k] = cur
		upperToKey[strings.ToUpper(k)] = k
	}
	appendNoProxy("NO_PROXY")
	if _, hasLower := merged["no_proxy"]; hasLower {
		appendNoProxy("no_proxy")
	}

	// Headless non-interactive guards.
	merged["CI"] = "1"
	merged["TERM"] = "dumb"
	merged["NO_COLOR"] = "1"
	upperToKey["CI"] = "CI"
	upperToKey["TERM"] = "TERM"
	upperToKey["NO_COLOR"] = "NO_COLOR"

	if len(prependPaths) > 0 {
		cleanDirs := make([]string, 0, len(prependPaths))
		for _, d := range prependPaths {
			if trimmed := strings.TrimSpace(d); trimmed != "" {
				cleanDirs = append(cleanDirs, trimmed)
			}
		}
		if len(cleanDirs) > 0 {
			pathKey := "PATH"
			if existing, ok := upperToKey["PATH"]; ok {
				pathKey = existing
			}
			sep := string(os.PathListSeparator)
			if cur := merged[pathKey]; cur != "" {
				merged[pathKey] = strings.Join(cleanDirs, sep) + sep + cur
			} else {
				merged[pathKey] = strings.Join(cleanDirs, sep)
			}
			upperToKey["PATH"] = pathKey
		}
	}

	// If caller isolates HOME / USERPROFILE (always true for .provena CLI runs),
	// strip inherited Windows/XDG host home pointers so child CLIs cannot escape
	// back into the host user's ~/.claude, ~/.codex, or ~/.cc-switch directories.
	isolatesHome := false
	for k := range extra {
		uk := strings.ToUpper(strings.TrimSpace(k))
		if uk == "HOME" || uk == "USERPROFILE" {
			isolatesHome = true
			break
		}
	}
	if isolatesHome {
		for _, drop := range []string{"HOME", "USERPROFILE", "HOMEDRIVE", "HOMEPATH", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
			if prev, exists := upperToKey[drop]; exists {
				delete(merged, prev)
				delete(upperToKey, drop)
			}
		}
	}

	for k, v := range extra {
		if strings.TrimSpace(k) == "" {
			continue
		}
		if prev, exists := upperToKey[strings.ToUpper(k)]; exists && prev != k {
			delete(merged, prev)
		}
		merged[k] = v
		upperToKey[strings.ToUpper(k)] = k
	}

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+merged[k])
	}
	return out
}

// PrependDirOf returns the parent directory of a command path if non-empty.
func PrependDirOf(cmdPath string) string {
	trimmed := strings.TrimSpace(cmdPath)
	if trimmed == "" {
		return ""
	}
	dir := filepath.Dir(trimmed)
	if dir == "." || dir == "" {
		return ""
	}
	return dir
}
