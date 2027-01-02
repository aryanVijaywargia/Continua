package main

import (
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestModuleBuild(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		info debug.BuildInfo
		want [3]string
	}{
		{
			name: "go install of a release",
			info: debug.BuildInfo{Main: debug.Module{Version: "v0.3.0"}},
			want: [3]string{"0.3.0", "unknown", "unknown"},
		},
		{
			name: "go build in a checkout",
			info: debug.BuildInfo{
				Main: debug.Module{Version: "v0.2.1-0.20261225000000-5dc486700000+dirty"},
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "5dc4867"},
					{Key: "vcs.time", Value: "2026-12-25T00:00:00Z"},
				},
			},
			want: [3]string{"0.2.1-0.20261225000000-5dc486700000+dirty", "5dc4867", "2026-12-25T00:00:00Z"},
		},
		{
			name: "a build without a version",
			info: debug.BuildInfo{Main: debug.Module{Version: "(devel)"}},
			want: [3]string{"dev", "unknown", "unknown"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			version, commit, date := moduleBuild(&tt.info, "dev", "unknown", "unknown")
			assert.Equal(t, tt.want, [3]string{version, commit, date})
		})
	}
}
