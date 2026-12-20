package workbench

import "testing"

func TestLogoSizeDimensions(t *testing.T) {
	tests := []struct {
		name       string
		size       logoSize
		wantWidth  float32
		wantHeight float32
		wantSaved  string
	}{
		{name: "small", size: logoSizeSmall, wantWidth: 110, wantHeight: 29, wantSaved: "small"},
		{name: "standard", size: logoSizeStandard, wantWidth: 138, wantHeight: 36, wantSaved: "standard"},
		{name: "large", size: logoSizeLarge, wantWidth: 166, wantHeight: 43, wantSaved: "large"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			width, height := test.size.dimensions()
			if width != test.wantWidth || height != test.wantHeight {
				t.Fatalf("dimensions = %.0fx%.0f, want %.0fx%.0f", width, height, test.wantWidth, test.wantHeight)
			}
			if got := test.size.saved(); got != test.wantSaved {
				t.Fatalf("saved = %q, want %q", got, test.wantSaved)
			}
		})
	}
}

func TestLogoSizeFromStringDefaultsToStandard(t *testing.T) {
	for _, value := range []string{"", "unknown", "standard"} {
		if got := logoSizeFromString(value); got != logoSizeStandard {
			t.Fatalf("logoSizeFromString(%q) = %v, want standard", value, got)
		}
	}
}
