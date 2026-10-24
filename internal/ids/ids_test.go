package ids

import (
	"strings"
	"testing"
)

func TestNewIsUUIDv7(t *testing.T) {
	a, b := New(), New()
	if !Valid(a) || a == b || a[14] != '7' {
		t.Fatalf("expected distinct UUIDv7 values, got %s %s", a, b)
	}
}

func TestDeviceName(t *testing.T) {
	cases := map[string][]string{
		"MAIN_RD__2ND_AVE":        {"Main Rd", "2nd Ave"},
		"VOORTREKKER_WEG":         {"Voortrekker-weg"},
		"N_3RD_STREET":            {"3rd Street"},
		"UNNAMED":                 {"", "  "},
		"CAFE_ROAD__RUE_DE_L_ETE": {"Café Road", "Rue de l'Été"},
	}
	for want, in := range cases {
		if got := DeviceName(in...); got != want {
			t.Errorf("DeviceName(%q) = %q, want %q", in, got, want)
		}
	}
	long := DeviceName(strings.Repeat("A", 100))
	if len(long) != MaxDeviceName {
		t.Fatalf("expected truncation to %d, got %d", MaxDeviceName, len(long))
	}
}

func TestUniqueDeviceNameStable(t *testing.T) {
	taken := map[string]bool{}
	first := UniqueDeviceName("MAIN_RD", "j1", taken)
	second := UniqueDeviceName("MAIN_RD", "j2", taken)
	if first != "MAIN_RD" || second == first || !strings.HasPrefix(second, "MAIN_RD_") {
		t.Fatalf("unexpected names %s %s", first, second)
	}
	again := UniqueDeviceName("MAIN_RD", "j2", map[string]bool{"MAIN_RD": true})
	if again != second {
		t.Fatalf("suffix must be stable: %s vs %s", again, second)
	}
}
