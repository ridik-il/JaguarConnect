package main

import (
	"runtime/debug"
	"testing"
)

func TestVersionLine(t *testing.T) {
	tests := []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{
			"clean commit",
			&debug.BuildInfo{
				Main: debug.Module{Version: "v0.1.0-rc1"},
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "0af4061aa"},
					{Key: "vcs.time", Value: "2026-12-18T10:00:00Z"},
					{Key: "vcs.modified", Value: "false"},
				},
			},
			"jaguarconnect v0.1.0-rc1 vcs.revision=0af4061aa vcs.time=2026-12-18T10:00:00Z vcs.modified=false",
		},
		{
			"no VCS information",
			&debug.BuildInfo{Main: debug.Module{Version: "(devel)"}},
			"jaguarconnect (devel) vcs.revision=unknown vcs.time=unknown vcs.modified=unknown",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := versionLine(tt.info); got != tt.want {
				t.Fatalf("versionLine =\n%q\nwant\n%q", got, tt.want)
			}
		})
	}
}
