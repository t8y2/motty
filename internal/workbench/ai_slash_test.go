package workbench

import "testing"

func TestSlashCommands(t *testing.T) {
	for _, s := range []string{"/etc/", "/usage.log", "/usage x", "x /usage", "/usage\n"} {
		if len(matchAICommands(s, false)) != 0 {
			t.Fatal(s)
		}
	}
	if len(matchAICommands("/u", false)) != 1 || len(matchAICommands("/", true)) != 0 {
		t.Fatal("filter")
	}
}
func TestUsagePanel(t *testing.T) {
	if usagePercent(41024, 128000) != 32 || usagePercent(1, 0) != -1 {
		t.Fatal("ratio")
	}
}

func TestUsageRatioEdges(t *testing.T) {
	for n, want := range map[int]string{0: "0%", 157: "<1%", 314: "2%", 8192: "50%", 16227: ">99%", 16384: "100%", 17000: "100%"} {
		if got := usageRatio(n, 16384); got != want {
			t.Fatalf("usage %d got %s want %s", n, got, want)
		}
	}
}
