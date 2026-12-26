package approvals

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Risk levels for pre-approval impact previews.
const (
	RiskLow    = "low"
	RiskMedium = "medium"
	RiskHigh   = "high"
)

const maxAffectedTargets = 12

// ImpactPreview is a deterministic, non-destructive summary of what approving
// a pending step would authorize. Secret-looking values are redacted.
type ImpactPreview struct {
	RiskLevel       string   `json:"risk_level"` // low | medium | high
	Summary         string   `json:"summary"`
	AffectedTargets []string `json:"affected_targets"`
	Reversible      any      `json:"reversible"` // bool or "unknown"
}

var (
	secretKeyRe = regexp.MustCompile(`(?i)(password|passwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|authorization|bearer|credential|session[_-]?id)`)
	secretValRe = regexp.MustCompile(`(?i)^(bearer\s+\S+|sk-[a-z0-9]{16,}|vr_[a-z0-9]{16,}|ghp_[a-z0-9]{20,}|xox[baprs]-[a-z0-9-]{10,}|-----begin)`)
)

var destructiveVerbs = map[string]bool{
	"delete": true, "remove": true, "destroy": true, "drop": true, "truncate": true,
	"wipe": true, "purge": true, "revoke": true, "terminate": true, "kill": true,
	"rm": true, "unlink": true, "shred": true, "format": true, "overwrite": true,
	"pay": true, "payout": true, "transfer": true, "wire": true, "refund": true,
	"execute": true, "exec": true, "run": true, "deploy": true, "publish": true,
	"send": true, "email": true, "notify": true, "post": true, "put": true, "patch": true,
}

var highRiskHints = map[string]bool{
	"production": true, "prod": true, "live": true, "root": true, "admin": true,
	"sudo": true, "network": true, "egress": true, "secret": true, "credential": true,
	"payment": true, "payout": true, "wire": true, "transfer": true, "invoice": true,
}

var irreversibleHints = map[string]bool{
	"delete": true, "destroy": true, "drop": true, "truncate": true, "wipe": true,
	"purge": true, "shred": true, "pay": true, "payout": true, "transfer": true,
	"wire": true, "send": true, "publish": true, "deploy": true,
}

// BuildImpactPreview derives a safe impact preview from activity + args.
func BuildImpactPreview(activity string, args json.RawMessage) ImpactPreview {
	activity = strings.TrimSpace(activity)
	flat := flattenArgs(args)
	targets := make([]string, 0, maxAffectedTargets)
	seen := map[string]bool{}
	risk := RiskLow
	reversible := any("unknown")
	destructive := false
	networky := false
	writey := false

	actLower := strings.ToLower(activity)
	for tok := range tokenize(actLower) {
		if destructiveVerbs[tok] {
			destructive = true
		}
		if highRiskHints[tok] {
			risk = bumpRisk(risk, RiskHigh)
		}
		if irreversibleHints[tok] {
			reversible = false
		}
	}

	for _, kv := range flat {
		keyLower := strings.ToLower(kv.key)
		valLower := strings.ToLower(kv.value)
		if secretKeyRe.MatchString(keyLower) || secretValRe.MatchString(strings.TrimSpace(kv.value)) {
			addTarget(&targets, seen, kv.key+"=[redacted]")
			risk = bumpRisk(risk, RiskHigh)
			continue
		}
		if looksSecret(kv.value) {
			addTarget(&targets, seen, kv.key+"=[redacted]")
			risk = bumpRisk(risk, RiskMedium)
			continue
		}
		label := kv.key + "=" + truncate(kv.value, 80)
		if kv.key == "" {
			label = truncate(kv.value, 80)
		}
		addTarget(&targets, seen, label)

		if strings.Contains(keyLower, "url") || strings.Contains(keyLower, "host") ||
			strings.Contains(keyLower, "endpoint") || strings.HasPrefix(valLower, "http://") ||
			strings.HasPrefix(valLower, "https://") {
			networky = true
			risk = bumpRisk(risk, RiskMedium)
		}
		if strings.Contains(keyLower, "path") || strings.Contains(keyLower, "file") ||
			strings.Contains(keyLower, "bucket") || strings.Contains(keyLower, "table") {
			writey = true
		}
		for tok := range tokenize(valLower + " " + keyLower) {
			if destructiveVerbs[tok] {
				destructive = true
			}
			if highRiskHints[tok] {
				risk = bumpRisk(risk, RiskHigh)
			}
			if irreversibleHints[tok] {
				reversible = false
			}
		}
	}

	if destructive {
		risk = bumpRisk(risk, RiskHigh)
	} else if writey || networky {
		risk = bumpRisk(risk, RiskMedium)
	}

	if reversible == any("unknown") && !destructive && !writey {
		reversible = true
	}

	summary := summarize(activity, risk, destructive, networky, writey, len(targets))
	if len(targets) == 0 && activity != "" {
		targets = []string{"activity=" + truncate(activity, 80)}
	}

	return ImpactPreview{
		RiskLevel:       risk,
		Summary:         summary,
		AffectedTargets: targets,
		Reversible:      reversible,
	}
}

type kv struct{ key, value string }

func flattenArgs(raw json.RawMessage) []kv {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return []kv{{key: "args", value: "[unparseable]"}}
	}
	out := make([]kv, 0, 8)
	walk("", v, &out)
	return out
}

func walk(prefix string, v any, out *[]kv) {
	if len(*out) >= maxAffectedTargets*2 {
		return
	}
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			key := k
			if prefix != "" {
				key = prefix + "." + k
			}
			walk(key, child, out)
		}
	case []any:
		for i, child := range t {
			key := fmt.Sprintf("%s[%d]", prefix, i)
			if prefix == "" {
				key = fmt.Sprintf("[%d]", i)
			}
			walk(key, child, out)
		}
	case string:
		*out = append(*out, kv{key: prefix, value: t})
	case float64:
		*out = append(*out, kv{key: prefix, value: trimFloat(t)})
	case bool:
		*out = append(*out, kv{key: prefix, value: fmt.Sprintf("%v", t)})
	case nil:
		*out = append(*out, kv{key: prefix, value: "null"})
	default:
		b, _ := json.Marshal(t)
		*out = append(*out, kv{key: prefix, value: string(b)})
	}
}

func trimFloat(f float64) string {
	if f == float64(int64(f)) {
		return fmt.Sprintf("%d", int64(f))
	}
	return fmt.Sprintf("%g", f)
}

func addTarget(targets *[]string, seen map[string]bool, label string) {
	if label == "" || seen[label] || len(*targets) >= maxAffectedTargets {
		return
	}
	seen[label] = true
	*targets = append(*targets, label)
}

func bumpRisk(cur, next string) string {
	rank := map[string]int{RiskLow: 1, RiskMedium: 2, RiskHigh: 3}
	if rank[next] > rank[cur] {
		return next
	}
	return cur
}

func tokenize(s string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, p := range strings.FieldsFunc(s, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-')
	}) {
		if p != "" {
			out[p] = struct{}{}
		}
	}
	return out
}

func looksSecret(v string) bool {
	v = strings.TrimSpace(v)
	if len(v) >= 32 && !strings.Contains(v, " ") && regexp.MustCompile(`^[A-Za-z0-9+/=_\-]{32,}$`).MatchString(v) {
		return true
	}
	return secretValRe.MatchString(v)
}

func truncate(s string, n int) string {
	if n <= 0 || s == "" {
		return s
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	runes := []rune(s)
	return string(runes[:n]) + "…"
}

func summarize(activity string, risk string, destructive, networky, writey bool, nTargets int) string {
	act := activity
	if act == "" {
		act = "step"
	}
	parts := []string{fmt.Sprintf("Approving %q", truncate(act, 60))}
	switch {
	case destructive:
		parts = append(parts, "may authorize a destructive or external side effect")
	case networky && writey:
		parts = append(parts, "may write data and reach network targets")
	case networky:
		parts = append(parts, "may reach network targets")
	case writey:
		parts = append(parts, "may modify files or resources")
	default:
		parts = append(parts, "continues the waiting business step")
	}
	if nTargets > 0 {
		parts = append(parts, fmt.Sprintf("(%d target%s listed)", nTargets, plural(nTargets)))
	}
	parts = append(parts, "— risk "+risk)
	return strings.Join(parts, " ")
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
