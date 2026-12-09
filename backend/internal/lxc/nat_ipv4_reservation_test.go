package lxc

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"clicd/internal/config"
)

func TestPlanBatchNATIPv4(t *testing.T) {
	network, err := config.ParseNATNetwork("10.0.3.0/28")
	if err != nil {
		t.Fatal(err)
	}
	occupied := map[string]bool{"10.0.3.4": true, "10.0.3.9": true}
	t.Run("default skips partial block", func(t *testing.T) {
		plan, err := planBatchNATIPv4(network, "", 3, occupied)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(plan.Addresses, []string{"10.0.3.5", "10.0.3.6", "10.0.3.7"}) || !slices.Equal(plan.Skipped, []string{"10.0.3.4"}) {
			t.Fatalf("unexpected plan: %+v", plan)
		}
	})
	t.Run("preferred start follows occupied addresses", func(t *testing.T) {
		plan, err := planBatchNATIPv4(network, "10.0.3.8", 2, occupied)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(plan.Addresses, []string{"10.0.3.10", "10.0.3.11"}) || !slices.Equal(plan.Skipped, []string{"10.0.3.9"}) {
			t.Fatalf("unexpected plan: %+v", plan)
		}
	})
	t.Run("never uses reserved or out of pool addresses", func(t *testing.T) {
		for _, start := range []string{"10.0.3.0", "10.0.3.1", "10.0.3.15", "10.0.4.2", "2001:db8::1", "bad"} {
			if _, err := planBatchNATIPv4(network, start, 2, nil); err == nil {
				t.Errorf("out of pool start %q accepted", start)
			}
		}
		if _, err := planBatchNATIPv4(network, "10.0.3.12", 4, nil); err == nil || !strings.Contains(err.Error(), "no contiguous block") {
			t.Fatalf("unavailable range error = %v", err)
		}
	})
}

func TestParseActiveDHCPLeases(t *testing.T) {
	data := "100 00:16:3e:22:33:44 10.0.3.3 expired *\n" +
		"300 00:16:3E:22:33:45 10.0.3.4 live *\n" +
		"0 00:16:3e:22:33:46 10.0.3.5 infinite *\n" +
		"0 555 2001:db8::1 lxc *\n"
	want := map[string]string{"10.0.3.4": "00:16:3e:22:33:45", "10.0.3.5": "00:16:3e:22:33:46"}
	if got := parseActiveDHCPLeases(data, 200); !maps.Equal(got, want) {
		t.Fatalf("leases = %v, want %v", got, want)
	}
}
