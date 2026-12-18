package config

import "testing"

// P1-1：多副本（LLM_GATEWAY_REPLICA_COUNT>1）默认关闭请求体镜像；单实例保持 true。
func TestApplyHotZoneDefaultsRequestMirrorByReplicas(t *testing.T) {
	cases := []struct {
		name     string
		replicas string
		want     bool
	}{
		{"unset", "", true},
		{"single", "1", true},
		{"multi2", "2", false},
		{"multi3", "3", false},
		{"invalid", "abc", true},
		{"zero", "0", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LLM_GATEWAY_REPLICA_COUNT", tc.replicas)
			t.Setenv("LLM_GATEWAY_HOTZONE_REQUEST_MIRROR", "")
			cfg := &StorageConfig{}
			cfg.ApplyHotZoneDefaults()
			if cfg.HotZone == nil || cfg.HotZone.RequestMirror == nil {
				t.Fatal("ApplyHotZoneDefaults must populate RequestMirror pointer")
			}
			if got := cfg.HotZone.RequestMirrorEnabled(!tc.want); got != tc.want {
				t.Fatalf("replicas=%q: RequestMirrorEnabled=%v, want %v", tc.replicas, got, tc.want)
			}
		})
	}
}

// 显式 env 优先于多副本默认值（opt-in / 显式关闭都由运维意图决定）。
func TestRequestMirrorEnvOverridesMultiReplicaDefault(t *testing.T) {
	t.Setenv("LLM_GATEWAY_REPLICA_COUNT", "2")
	for _, raw := range []string{"true", "false"} {
		t.Run(raw, func(t *testing.T) {
			t.Setenv("LLM_GATEWAY_HOTZONE_REQUEST_MIRROR", raw)
			cfg := LoadStorageConfigFromEnv()
			cfg.ApplyHotZoneDefaults()
			want := raw == "true"
			if got := cfg.HotZone.RequestMirrorEnabled(!want); got != want {
				t.Fatalf("env=%q: RequestMirrorEnabled=%v, want %v", raw, got, want)
			}
		})
	}
}
