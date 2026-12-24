package localgateway

import "testing"

func TestResolveModelUsesTheProfile(t *testing.T) {
	cfg := testConfig()
	cfg.Profile = "budget"
	cfg.ModelBudget = "small"
	cfg.ModelBalanced = "medium"
	cfg.ModelQuality = "large"

	got, err := cfg.ResolveModel("")
	if err != nil || got != "small" {
		t.Fatalf("default profile: %q %v", got, err)
	}
	got, err = cfg.ResolveModel("quality")
	if err != nil || got != "large" {
		t.Fatalf("quality: %q %v", got, err)
	}
	got, err = cfg.ResolveModel("llama")
	if err != nil || got != "llama" {
		t.Fatalf("explicit model: %q %v", got, err)
	}
	cfg.ModelBudget = ""
	if _, err := cfg.ResolveModel("budget"); err == nil {
		t.Fatal("budget without a model succeeded")
	}
}
