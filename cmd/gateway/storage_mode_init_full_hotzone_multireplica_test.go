package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kaixuan/llm-gateway-go/monitoring"
)

// P1-1：多副本形态默认不装配请求体镜像（nodes 各写本地卷会碎片化且无读路径）。
func TestInitFullHotZoneRequestMirrorDisabledByDefaultInMultiReplica(t *testing.T) {
	pinHotZoneSettingsEnv(t)
	t.Setenv("LLM_GATEWAY_HOTZONE_REQUEST_MIRROR", "")
	t.Setenv("LLM_GATEWAY_REPLICA_COUNT", "2")
	cfg := fullHotZoneConfigForTest(t)

	rt, err := initStorageMode(nil, cfg)
	require.NoError(t, err)
	require.NotNil(t, rt)
	defer rt.Shutdown()

	require.Nil(t, rt.requestMirror, "multi-replica default must not assemble request mirror")
	require.Nil(t, rt.bodyMirrorFn())
	require.Empty(t, rt.requestMirrorDir())
	require.False(t, monitoring.Default().Snapshot()["mirror"].(map[string]interface{})["hotzone_on"].(bool))
}

// 多副本下运维仍可显式 opt-in（LLM_GATEWAY_HOTZONE_REQUEST_MIRROR=true）。
func TestInitFullHotZoneRequestMirrorExplicitOptInInMultiReplica(t *testing.T) {
	pinHotZoneSettingsEnv(t)
	t.Setenv("LLM_GATEWAY_REPLICA_COUNT", "2")
	cfg := fullHotZoneConfigForTest(t)
	on := true
	cfg.HotZone.RequestMirror = &on // loadStorageConfig 已把 LLM_GATEWAY_HOTZONE_REQUEST_MIRROR=true 落为指针

	rt, err := initStorageMode(nil, cfg)
	require.NoError(t, err)
	require.NotNil(t, rt)
	defer rt.Shutdown()

	require.NotNil(t, rt.requestMirror)
	require.NotNil(t, rt.bodyMirrorFn())
	require.NotEmpty(t, rt.requestMirrorDir())
	require.True(t, monitoring.Default().Snapshot()["mirror"].(map[string]interface{})["hotzone_on"].(bool))
}
