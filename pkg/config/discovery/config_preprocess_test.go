package discovery

import "testing"

func TestConfigPreProcessIndependentWatchPeriodDefaults(t *testing.T) {
	c1 := &Config{
		Properties: Properties{
			ServiceWatchPeriod: 0,
			ConfigWatchPeriod:  42,
		},
	}
	if err := c1.PreProcess(); err != nil {
		t.Fatalf("PreProcess failed: %v", err)
	}
	if c1.Properties.ServiceWatchPeriod != defaultServiceWatchPeriod {
		t.Fatalf("expected default ServiceWatchPeriod %d, got %d", defaultServiceWatchPeriod, c1.Properties.ServiceWatchPeriod)
	}
	if c1.Properties.ConfigWatchPeriod != 42 {
		t.Fatalf("expected explicit ConfigWatchPeriod 42 to be preserved, got %d", c1.Properties.ConfigWatchPeriod)
	}

	c2 := &Config{
		Properties: Properties{
			ServiceWatchPeriod: 15,
			ConfigWatchPeriod:  0,
		},
	}
	if err := c2.PreProcess(); err != nil {
		t.Fatalf("PreProcess failed: %v", err)
	}
	if c2.Properties.ServiceWatchPeriod != 15 {
		t.Fatalf("expected explicit ServiceWatchPeriod 15 to be preserved, got %d", c2.Properties.ServiceWatchPeriod)
	}
	if c2.Properties.ConfigWatchPeriod != defaultConfigWatchPeriod {
		t.Fatalf("expected default ConfigWatchPeriod %d, got %d", defaultConfigWatchPeriod, c2.Properties.ConfigWatchPeriod)
	}
}
