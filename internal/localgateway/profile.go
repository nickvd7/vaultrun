package localgateway

import (
	"fmt"
	"strings"
)

// ResolveModel maps a routing profile to the model configured for it.
// budget, balanced and quality are profiles. Any other name is passed through
// as the model. An empty request uses LOCAL_GATEWAY_PROFILE, then the default model.
func (c Config) ResolveModel(requested string) (string, error) {
	name := strings.TrimSpace(requested)
	if name == "" {
		name = strings.TrimSpace(c.Profile)
	}
	if name == "" {
		name = strings.TrimSpace(c.DefaultModel)
	}
	switch name {
	case "budget", "balanced", "quality":
		model := c.profileModel(name)
		if model == "" {
			return "", fmt.Errorf("routing profile %s has no model; set LOCAL_GATEWAY_MODEL_%s", name, strings.ToUpper(name))
		}
		return model, nil
	case "":
		return "", fmt.Errorf("model is required (or set LOCAL_GATEWAY_DEFAULT_MODEL or LOCAL_GATEWAY_PROFILE)")
	default:
		return name, nil
	}
}

func (c Config) profileModel(name string) string {
	switch name {
	case "budget":
		return strings.TrimSpace(c.ModelBudget)
	case "balanced":
		return strings.TrimSpace(c.ModelBalanced)
	case "quality":
		return strings.TrimSpace(c.ModelQuality)
	default:
		return ""
	}
}
