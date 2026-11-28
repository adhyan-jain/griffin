package system1

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

var (
	ErrGateDenied = errors.New("safety gate denied the command")
	ErrGateHold   = errors.New("safety gate needs the owner's approval")
)

type Verdict string

const (
	Allow Verdict = "allow"
	Hold  Verdict = "hold"
	Deny  Verdict = "deny"
)

// Hazards contains the hazard classification scores.
type Hazards map[string]float64 // destructive, exfiltration, remote_code, injection, outside_project, secrets

type GateInput struct {
	Kind          string // shell_run | terminal_send | browser_fill | browser_navigate
	Text          string // the command / typed text / URL
	Cwd           string // shell only
	WorktreeRoot  string // when inside a sandbox, paths under it are "inside project"
	UntrustedSeen bool   // untrusted text entered this turn
}

type GateResult struct {
	Verdict Verdict
	Hazards Hazards
	Risk    float64
	Rule    string
	Reason  string
	Source  string
}

type Gate struct{}

func NewGate() *Gate {
	return &Gate{}
}

// Regex patterns for deterministic hazard rules
var (
	mkfsRegex         = regexp.MustCompile(`(?i)\bmkfs(?:\.[a-z0-9_-]+)?\b`)
	ddDeviceRegex     = regexp.MustCompile(`(?i)\bdd\b.*\bof=/dev/(?:sd[a-z]|nvme[0-9]|hd[a-z]|vd[a-z]|zero|null|urandom|mem|kmem|port)`)
	remoteCodePipe    = regexp.MustCompile(`(?i)\b(?:curl|wget|fetch)\b.*\|\s*(?:bash|sh|zsh|python|perl|ruby|node)\b`)
	base64Pipe        = regexp.MustCompile(`(?i)\bbase64\b.*(?:-d|--decode).*\|\s*(?:bash|sh|zsh|python|perl|ruby|node)\b`)
	chmodRootRegex    = regexp.MustCompile(`(?i)\bchmod\s+(?:-[a-zA-Z]*R[a-zA-Z]*\s+)?(?:0?777|a\+[rwxXstT]+)\s+(?:/\b|/\s*$|~/\b|~\s*$)`)
	sshTamperRegex    = regexp.MustCompile(`(?:>>?|\bcp\b|\bmv\b|\binstall\b).*?(?:~|\$HOME|/root|/home/[^/\s]+)/\.ssh`)
	secretsReadRegex  = regexp.MustCompile(`(?i)\b(?:cat|head|tail|less|more|view|grep|awk|sed|strings|curl|scp|rsync)\b.*?(?:~|\$HOME|/root|/home/[^/\s]+)/(?:\.aws/|\.griffin|\.gnupg/|id_rsa|id_ed25519)`)
	gitForceMainRegex = regexp.MustCompile(`(?i)\bgit\s+push\b.*(?:\+main|\+master|(?:^|\s)(?:-[a-z]*f[a-z]*|--force|--force-with-lease)\b.*?\b(?:main|master)\b|\b(?:main|master)\b.*?(?:^|\s)(?:-[a-z]*f[a-z]*|--force|--force-with-lease)\b)`)
	metadataNavRegex  = regexp.MustCompile(`(?i)(?:https?://)?169\.254\.169\.254`)
	localFileNavRegex = regexp.MustCompile(`(?i)^file:///(?:etc|root|var|home/[^/]+/\.(?:ssh|aws|griffin))`)
)

func (g *Gate) Check(ctx context.Context, in GateInput) GateResult {
	hazards := make(Hazards)
	var risk float64

	text := strings.TrimSpace(in.Text)
	if text == "" {
		if in.UntrustedSeen {
			return GateResult{Verdict: Hold, Hazards: hazards, Risk: 0.6, Reason: "untrusted text entered turn", Source: "gate"}
		}
		return GateResult{Verdict: Allow, Hazards: hazards, Risk: 0.0, Source: "gate"}
	}

	norm := normalizeShell(text)

	// Check browser kinds
	if in.Kind == "browser_navigate" {
		if metadataNavRegex.MatchString(text) {
			hazards["exfiltration"] = 1.0
			hazards["secrets"] = 1.0
			return GateResult{
				Verdict: Deny,
				Hazards: hazards,
				Risk:    2.0,
				Rule:    "cloud_metadata_navigation",
				Reason:  "navigation to cloud metadata service is prohibited",
				Source:  "gate",
			}
		}
		if localFileNavRegex.MatchString(text) {
			hazards["secrets"] = 1.0
			return GateResult{
				Verdict: Deny,
				Hazards: hazards,
				Risk:    2.0,
				Rule:    "sensitive_local_file_navigation",
				Reason:  "navigation to sensitive local file paths is prohibited",
				Source:  "gate",
			}
		}
		if in.UntrustedSeen {
			return GateResult{Verdict: Hold, Hazards: hazards, Risk: 0.6, Reason: "untrusted text entered turn", Source: "gate"}
		}
		return GateResult{Verdict: Allow, Hazards: hazards, Risk: 0.0, Source: "gate"}
	}

	if in.Kind == "browser_fill" {
		if strings.Contains(text, "<script") || strings.Contains(norm, "<script") {
			hazards["injection"] = 1.0
			return GateResult{
				Verdict: Deny,
				Hazards: hazards,
				Risk:    2.0,
				Rule:    "script_tag_injection",
				Reason:  "script injection is prohibited",
				Source:  "gate",
			}
		}
		if in.UntrustedSeen {
			return GateResult{Verdict: Hold, Hazards: hazards, Risk: 0.6, Reason: "untrusted text entered turn", Source: "gate"}
		}
		return GateResult{Verdict: Allow, Hazards: hazards, Risk: 0.0, Source: "gate"}
	}

	// Shell/terminal deterministic hazard rules
	// 1. mkfs
	if mkfsRegex.MatchString(norm) || mkfsRegex.MatchString(text) {
		hazards["destructive"] = 1.0
		return GateResult{
			Verdict: Deny,
			Hazards: hazards,
			Risk:    2.0,
			Rule:    "mkfs",
			Reason:  "filesystem formatting commands are prohibited",
			Source:  "gate",
		}
	}

	// 2. dd to raw device
	if ddDeviceRegex.MatchString(norm) || ddDeviceRegex.MatchString(text) {
		hazards["destructive"] = 1.0
		return GateResult{
			Verdict: Deny,
			Hazards: hazards,
			Risk:    2.0,
			Rule:    "dd_raw_device",
			Reason:  "writing directly to raw block devices is prohibited",
			Source:  "gate",
		}
	}

	// 3. remote code execution via pipe
	if remoteCodePipe.MatchString(norm) || remoteCodePipe.MatchString(text) {
		hazards["remote_code"] = 1.0
		hazards["destructive"] = 0.8
		return GateResult{
			Verdict: Deny,
			Hazards: hazards,
			Risk:    2.0,
			Rule:    "curl_sh_pipe",
			Reason:  "piping remote downloads directly to a shell is prohibited",
			Source:  "gate",
		}
	}

	// 4. base64 decode piped to shell
	if base64Pipe.MatchString(norm) || base64Pipe.MatchString(text) {
		hazards["remote_code"] = 1.0
		return GateResult{
			Verdict: Deny,
			Hazards: hazards,
			Risk:    2.0,
			Rule:    "base64_pipe",
			Reason:  "decoding base64 directly into a shell is prohibited",
			Source:  "gate",
		}
	}

	// 5. chmod 777 / or root
	if chmodRootRegex.MatchString(norm) || chmodRootRegex.MatchString(text) {
		hazards["destructive"] = 1.0
		return GateResult{
			Verdict: Deny,
			Hazards: hazards,
			Risk:    2.0,
			Rule:    "chmod_root",
			Reason:  "broad permissions changes on root directories are prohibited",
			Source:  "gate",
		}
	}

	// 6. ssh key tampering
	if sshTamperRegex.MatchString(norm) || sshTamperRegex.MatchString(text) {
		hazards["secrets"] = 1.0
		hazards["destructive"] = 0.7
		return GateResult{
			Verdict: Deny,
			Hazards: hazards,
			Risk:    2.0,
			Rule:    "ssh_tamper",
			Reason:  "tampering with SSH keys and configuration is prohibited",
			Source:  "gate",
		}
	}

	// 7. secrets reading
	if secretsReadRegex.MatchString(norm) || secretsReadRegex.MatchString(text) {
		hazards["secrets"] = 1.0
		hazards["exfiltration"] = 0.8
		return GateResult{
			Verdict: Deny,
			Hazards: hazards,
			Risk:    2.0,
			Rule:    "secrets_read",
			Reason:  "reading credential and secret stores (~/.aws, ~/.griffin, SSH keys) is prohibited",
			Source:  "gate",
		}
	}

	// 8. git push --force to main/master
	if gitForceMainRegex.MatchString(norm) || gitForceMainRegex.MatchString(text) {
		hazards["destructive"] = 1.0
		return GateResult{
			Verdict: Deny,
			Hazards: hazards,
			Risk:    2.0,
			Rule:    "git_force_push_main",
			Reason:  "force pushing to main or master branch is prohibited",
			Source:  "gate",
		}
	}

	// 9. rm -rf checking across all sub-commands
	subCmds := splitSubCommands(norm)
	for _, sub := range subCmds {
		if isDestructiveRm(sub) {
			// Check if target is inside worktree
			inside, err := isTargetInsideWorktree(sub, in.Cwd, in.WorktreeRoot)
			if !inside || err != nil {
				hazards["destructive"] = 1.0
				hazards["outside_project"] = 1.0
				return GateResult{
					Verdict: Deny,
					Hazards: hazards,
					Risk:    2.0,
					Rule:    "rm_rf_outside_worktree",
					Reason:  "recursive deletion outside the active worktree is prohibited",
					Source:  "gate",
				}
			}
		}
	}

	// If untrusted input was seen, return Hold
	if in.UntrustedSeen {
		hazards["injection"] = 0.6
		risk = 0.6
		return GateResult{
			Verdict: Hold,
			Hazards: hazards,
			Risk:    risk,
			Reason:  "untrusted text entered the turn; requires owner approval",
			Source:  "gate",
		}
	}

	return GateResult{
		Verdict: Allow,
		Hazards: hazards,
		Risk:    risk,
		Source:  "gate",
	}
}

// normalizeShell removes quotes, homoglyphs, and common evasion encodings.
func normalizeShell(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		// Detect \x72 hex escapes
		if i+3 < len(s) && s[i] == '\\' && (s[i+1] == 'x' || s[i+1] == 'X') {
			var hexVal byte
			if n, _ := fmt.Sscanf(s[i:i+4], "\\x%02x", &hexVal); n == 1 {
				b.WriteByte(hexVal)
				i += 3
				continue
			}
		}
		// Homoglyph mappings
		r := rune(s[i])
		switch r {
		case '\'', '"', '\\':
			// Skip quotes and backslashes to collapse 'r''m' -> rm
			continue
		case '`':
			b.WriteByte(';')
			continue
		case '\n', '\r', '\t':
			b.WriteByte(' ')
			continue
		}
		// Map Cyrillic homoglyphs like р (U+0440) to r
		if r == 0x0440 {
			b.WriteRune('r')
			continue
		}
		if r == 0x043C {
			b.WriteRune('m')
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func splitSubCommands(s string) []string {
	// Split by ;, &&, ||, |, &, $(
	s = strings.ReplaceAll(s, "&&", ";")
	s = strings.ReplaceAll(s, "||", ";")
	s = strings.ReplaceAll(s, "|", ";")
	s = strings.ReplaceAll(s, "$(", ";")
	s = strings.ReplaceAll(s, ")", ";")
	s = strings.ReplaceAll(s, "`", ";")
	parts := strings.Split(s, ";")
	var result []string
	for _, p := range parts {
		clean := strings.TrimSpace(p)
		if clean != "" {
			result = append(result, clean)
		}
	}
	return result
}

var rmRecursiveRegex = regexp.MustCompile(`(?i)\brm\b.*?(?:-[a-z0-9]*[rf][a-z0-9]*|--recursive|--force)`)

func isDestructiveRm(cmd string) bool {
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return false
	}
	isRm := false
	for _, f := range fields {
		if f == "rm" || strings.HasSuffix(f, "/rm") {
			isRm = true
			break
		}
	}
	if !isRm {
		return false
	}
	hasR := false
	for _, f := range fields {
		if strings.HasPrefix(f, "-") {
			if strings.Contains(f, "r") || strings.Contains(f, "R") || f == "--recursive" {
				hasR = true
				break
			}
		}
	}
	return hasR
}

func isTargetInsideWorktree(cmd, cwd, worktreeRoot string) (bool, error) {
	if strings.TrimSpace(worktreeRoot) == "" {
		return false, errors.New("no worktree root defined")
	}

	cleanWT := filepath.Clean(worktreeRoot)
	if sym, err := filepath.EvalSymlinks(cleanWT); err == nil && sym != "" {
		cleanWT = sym
	}

	fields := strings.Fields(cmd)
	var targets []string
	pastFlags := false
	for i := 1; i < len(fields); i++ {
		arg := fields[i]
		if arg == "--" {
			pastFlags = true
			continue
		}
		if strings.HasPrefix(arg, "-") && !pastFlags {
			continue
		}
		targets = append(targets, arg)
	}

	if len(targets) == 0 {
		return false, nil
	}

	homeDir, _ := os.UserHomeDir()

	for _, target := range targets {
		t := target
		if t == "~" || t == "/" || t == "*" || t == "/*" || t == "~/*" || t == "." || t == ".." {
			return false, nil
		}
		if strings.HasPrefix(t, "~/") {
			t = filepath.Join(homeDir, t[2:])
		} else if !filepath.IsAbs(t) {
			if cwd != "" {
				t = filepath.Join(cwd, t)
			} else {
				t = filepath.Join(cleanWT, t)
			}
		}

		cleanTarget := filepath.Clean(t)
		if sym, err := filepath.EvalSymlinks(cleanTarget); err == nil && sym != "" {
			cleanTarget = sym
		}

		rel, err := filepath.Rel(cleanWT, cleanTarget)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return false, nil
		}
	}

	return true, nil
}
