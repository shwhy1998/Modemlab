package phy

import (
	"errors"
	"testing"
)

func TestReadEnergy(t *testing.T) {
	tests := []struct {
		name      string
		output    string
		err       error
		wantEEE   bool
		wantKnown bool
	}{
		{
			name: "zwrt_f7005tv3_lan1_enabled_inactive",
			output: `EEE settings for lan1:
enabled - inactive
disabled
	Supported EEE link modes:  100baseT/Full
	                           1000baseT/Full
	                           2500baseT/Full
	Advertised EEE link modes:  100baseT/Full
`,
			wantEEE:   true,
			wantKnown: true,
		},
		{
			name: "zwrt_f7005tv3_lan1_disabled",
			output: `EEE settings for lan1:
disabled
disabled
	Supported EEE link modes:  100baseT/Full
`,
			wantEEE:   false,
			wantKnown: true,
		},
		{
			name: "standard_ethtool_enabled",
			output: `EEE Settings for lan1:
	EEE status: enabled - active
	Tx LPI: 17 (us)
`,
			wantEEE:   true,
			wantKnown: true,
		},
		{
			name: "standard_ethtool_disabled",
			output: `EEE Settings for lan1:
	EEE status: disabled
`,
			wantEEE:   false,
			wantKnown: true,
		},
		{
			name:      "unsupported_port",
			output:    "netlink error: Not supported\n",
			err:       errors.New("exit status 75"),
			wantEEE:   false,
			wantKnown: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ReadEnergy(func(string, ...string) (string, error) {
				return tc.output, tc.err
			}, "lan1")
			if got.EEE != tc.wantEEE || got.EEEKnown != tc.wantKnown {
				t.Fatalf("ReadEnergy() = %+v, want {EEE:%v EEEKnown:%v}", got, tc.wantEEE, tc.wantKnown)
			}
		})
	}
}
