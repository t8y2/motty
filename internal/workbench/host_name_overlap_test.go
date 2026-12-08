//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestHostNameDoesNotOverlapAddress(t *testing.T) {
	cases := []struct {
		name      string
		group     string
		notes     string
		fields    hostListFields
		hostLabel string
		user      string
	}{
		{
			name:      "default_ungrouped_long_label",
			hostLabel: "10.24.100.200-production-service-cluster-prd运维)",
			user:      "scapp-production-service-administrator-account",
		},
		{
			name:      "default_grouped_long_label",
			group:     "生产",
			hostLabel: "10.24.100.200-production-service-cluster-prd运维)",
			user:      "scapp-production-service-administrator-account",
		},
		{
			name:      "default_nested_group_long_label",
			group:     "生产/核心",
			hostLabel: "10.24.100.200-production-service-cluster-prd运维)",
			user:      "scapp-production-service-administrator-account",
		},
		{
			name:      "with_notes_long_label",
			group:     "生产",
			notes:     "Owner: Alice",
			hostLabel: "10.24.100.200-production-service-cluster-prd运维)",
			user:      "scapp-production-service-administrator-account",
		},
		{
			name:      "configured_hide_tags_long_label",
			group:     "生产",
			fields:    hostListFields{hideTags: true},
			hostLabel: "10.24.100.200-production-service-cluster-prd运维)",
			user:      "scapp-production-service-administrator-account",
		},
		{
			name:      "very_long_label_ellipsis",
			group:     "生产",
			hostLabel: "10.24.100.200-very-long-production-database-primary-replica-eu-central-1-prd运维-extra-suffix",
			user:      "scapp-very-long-username-that-must-also-ellipsize-before-address",
		},
	}

	widths := []float32{760, 900, 1024, 1200, 1400}

	for _, tc := range cases {
		for _, width := range widths {
			t.Run(fmt.Sprintf("%s/w%.0f", tc.name, width), func(t *testing.T) {
				state := newTestState(t, testOptions(t))
				state.hosts[0].Label = tc.hostLabel
				state.hosts[0].Group = tc.group
				state.hosts[0].Notes = tc.notes
				state.hosts[0].Address = "10.24.100.200"
				state.hosts[0].Port = 22
				state.hosts[0].User = tc.user
				state.hosts[0].target = hostTarget(state.hosts[0])
				state.hostFields = tc.fields
				state.syncVisible()

				var canvas gfx.Canvas
				state.Paint(&canvas, gfx.Size{Width: width, Height: 900})

				var nameText, subText, addrText gfx.Text
				var foundName, foundSub, foundAddr bool
				for _, txt := range canvas.Texts() {
					if !foundName && strings.HasPrefix(txt.Value, "10.24.100.200-") {
						nameText = txt
						foundName = true
					}
					if !foundSub && strings.HasPrefix(txt.Value, "scapp-") {
						subText = txt
						foundSub = true
					}
					if !foundAddr && (txt.Value == state.hosts[0].target || strings.HasPrefix(txt.Value, "10.24.100.200:")) {
						addrText = txt
						foundAddr = true
					}
				}
				if !foundName {
					t.Fatalf("host name text not found in canvas")
				}
				if !foundAddr {
					// Narrow rows may legitimately hide the address column when addressWidth < 60.
					return
				}
				const minGap = float32(7.5) // columnGap is 8px; allow 0.5px float rounding
				nameRight := nameText.Bounds.X + nameText.Bounds.Width
				if nameRight > addrText.Bounds.X-minGap {
					t.Errorf("host name intrudes on address column: name=%q bounds=%+v (right=%.1f) vs addr=%q bounds=%+v (left=%.1f), gap=%.1fpx",
						nameText.Value, nameText.Bounds, nameRight,
						addrText.Value, addrText.Bounds, addrText.Bounds.X,
						addrText.Bounds.X-nameRight)
				}
				if foundSub {
					subRight := subText.Bounds.X + subText.Bounds.Width
					if subRight > addrText.Bounds.X-minGap {
						t.Errorf("host subtitle intrudes on address column: sub=%q bounds=%+v (right=%.1f) vs addr=%q bounds=%+v (left=%.1f), gap=%.1fpx",
							subText.Value, subText.Bounds, subRight,
							addrText.Value, addrText.Bounds, addrText.Bounds.X,
							addrText.Bounds.X-subRight)
					}
				}
			})
		}
	}
}
