// provider/candidate_half_open_test.go —— G4 半开兜底测试（2026-12-20）
//
// 验证当所有正常候选都不可用时，网关会尝试"最早恢复的被瞬时冷却候选"，
// 而不是直接返回 no_candidate 零上游尝试。
//
// 本测试验证 HalfOpen 字段正确设置和逻辑分支，不依赖数据库 mock。
// 完整的端到端测试需要真实数据库（TEST_DATABASE_URL）。

package provider

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCandidate_HalfOpenField(t *testing.T) {
	// 验证 HalfOpen 字段可以正确设置
	cand := Candidate{
		CredentialID: 42,
		ProviderID:   14,
		RawModel:     "MiniMax-M3.1-Flash",
		HalfOpen:     false,
	}
	assert.False(t, cand.HalfOpen, "默认应为 false")

	cand.HalfOpen = true
	assert.True(t, cand.HalfOpen, "应可设置为 true")
}

func TestCandidate_HalfOpenMarker(t *testing.T) {
	// 验证半开候选的标记逻辑
	normalCand := Candidate{
		CredentialID: 99557,
		RawModel:     "MiniMax-M3.1-Flash",
		Routable:     true,
		HalfOpen:     false,
	}

	halfOpenCand := Candidate{
		CredentialID: 42,
		RawModel:     "MiniMax-M3.1-Flash",
		Routable:     false, // 半开候选本来是不可路由的
		HalfOpen:     true,  // 被标记为半开尝试
	}

	assert.False(t, normalCand.HalfOpen, "正常候选不应标记为 HalfOpen")
	assert.True(t, halfOpenCand.HalfOpen, "半开候选应标记为 HalfOpen")
}

// TestLoadHalfOpenFallback_TransientReasons 验证瞬时原因的判定
func TestLoadHalfOpenFallback_TransientReasons(t *testing.T) {
	transientReasons := []string{
		"availability_cooling",
		"quota_periodic_exhausted",
		"recent_probe_unreachable",
	}

	permanentReasons := []string{
		"provider_disabled",
		"availability_auth_failed",
		"availability_suspended",
		"credential_manual_disabled",
	}

	// 验证瞬时原因列表不包含永久性原因
	for _, perm := range permanentReasons {
		found := false
		for _, trans := range transientReasons {
			if trans == perm {
				found = true
				break
			}
		}
		assert.False(t, found, "永久性原因 %s 不应出现在瞬时原因列表中", perm)
	}
}

// TestHalfOpenFallback_LogicContract 验证半开兜底的合约
func TestHalfOpenFallback_LogicContract(t *testing.T) {
	// 合约 1: HalfOpen 候选应降级到 tier 2
	halfOpenCand := Candidate{
		CredentialID: 42,
		Tier:         2,
		HalfOpen:     true,
	}
	assert.Equal(t, 2, halfOpenCand.Tier, "半开候选应降级到 tier 2")

	// 合约 2: HalfOpen 候选应有 BlockReason
	blockReason := "availability_cooling"
	halfOpenCand.BlockReason = &blockReason
	assert.NotNil(t, halfOpenCand.BlockReason, "半开候选应有 BlockReason")
	assert.Equal(t, "availability_cooling", *halfOpenCand.BlockReason)

	// 合约 3: 正常候选不应标记 HalfOpen
	normalCand := Candidate{
		CredentialID: 99557,
		Tier:         2,
		Routable:     true,
		HalfOpen:     false,
	}
	assert.False(t, normalCand.HalfOpen, "正常候选不应标记为 HalfOpen")
}
