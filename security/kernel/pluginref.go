package kernel

import (
	"fmt"
	"slices"

	"github.com/kaixuan/llm-gateway/sdk/secplug"
)

// DefaultExternalPluginPriority 是「未在清单里声明优先级」的外置安全插件的
// 默认优先级。
//
// ★ 取 50 的理由：内置默认插件用 100（cmd/gateway/security_kernel_init.go），
// 而 kernel 的优先级口径是**数值小者胜**（见 RegisterExternal 的门禁）⇒
// 50 让一份**显式声明了 overrides_builtin** 的外置清单可以合法接管内置点位，
// 同时「低优先级」（数值更大，例如 200）的外置插件会被既有门禁直接拒绝。
const DefaultExternalPluginPriority = 50

// PluginRefOptions 携带「security.json 无法自己声明」的那部分运行时事实：
// 版本、验签状态、健康状态、优先级、当前 profile。
//
// ★ 为什么这些不进清单：清单描述的是**插件包**，而这些字段描述的是**这次部署**
// ⇒ 把它们混进清单等于让插件自己给自己发合格证。
type PluginRefOptions struct {
	// Version 是插件版本（取自 plugin-manifest.json）。
	Version string

	// SignatureVerified 表示插件包签名已用配置的签名公钥验证通过。
	SignatureVerified bool

	// Healthy 表示插件当前可服务（探活通过）。
	Healthy bool

	// Priority 排序同一执行点上的候选插件；**数值小者胜**。
	Priority int

	// Profile 决定取清单里的哪个失败策略：ProfileBank 优先用
	// bank_profile_failure_policy，否则用 failure_policy。
	Profile Profile
}

// PluginRefFromSecurityManifest 把一份已通过校验的 security.json
// （secplug.SecurityManifest）映射成内核侧的 PluginRef。
//
// 这是**插件侧声明 → 内核侧绑定**的唯一映射点：清单里每一个有安全含义的
// 字段（data_access / trust_domain / network_egress / failure_policy /
// overrides_builtin / points）都逐字带过去，因此两侧不会各说各话。
//
// 失败策略的仲裁语义**保持现状**（见 policy.go 的 secplugRegistration：
// 外置插件在 default profile 下仍按既有 DecideFailure 口径回退内置），
// 本映射不改变它。
func PluginRefFromSecurityManifest(sec *secplug.SecurityManifest, opts PluginRefOptions) (PluginRef, error) {
	if sec == nil {
		return PluginRef{}, fmt.Errorf("security manifest is required")
	}
	if sec.PluginID == "" {
		return PluginRef{}, fmt.Errorf("security manifest plugin_id is required")
	}
	if !sec.Kind.Valid() {
		return PluginRef{}, fmt.Errorf("security manifest %q has invalid kind %q", sec.PluginID, sec.Kind)
	}

	failurePolicy := sec.FailurePolicy
	if opts.Profile == ProfileBank && sec.BankProfileFailurePolicy != "" {
		failurePolicy = sec.BankProfileFailurePolicy
	}

	ref := PluginRef{
		PluginID:              sec.PluginID,
		CapabilityID:          sec.CapabilityID,
		Version:               opts.Version,
		SecurityClass:         sec.SecurityClass,
		Builtin:               false,
		Kind:                  sec.Kind,
		DataAccess:            sec.DataAccess,
		TrustDomain:           sec.TrustDomain,
		RequiresNetworkEgress: len(sec.NetworkEgress) > 0,
		Priority:              opts.Priority,
		SignatureVerified:     opts.SignatureVerified,
		Healthy:               opts.Healthy,
		FailurePolicy:         failurePolicy,
		OverridesBuiltin:      sec.OverridesBuiltin,
		Points:                slices.Clone(sec.Points),
	}
	// 复用与运行时注册完全相同的数据边界门禁（明文 + 出网 / 明文 + 不可信域）。
	if err := ValidatePluginAccess(ref); err != nil {
		return PluginRef{}, err
	}
	return ref, nil
}

// RegisterExternalManifest 把 security.json 映射成 PluginRef 并在内核的
// 每个声明执行点上注册它。
//
// 返回实际注册成功的执行点。跳过（不注册）的执行点**不是错误**：清单没有
// 声明 overrides_builtin 时，外置插件无权接管同一执行点上的内置默认插件，
// 内置插件继续服务——这正是 sdk/secplug.Resolver 的既有语义。
//
// 其余门禁与 RegisterExternal 完全一致：
//   - Bank profile 下未验签的外置插件直接被拒；
//   - 优先级低于在位插件（含内置默认插件）的外置插件被拒；
//   - 不健康的外置插件在评估期按 secplug.RegistrationEligible 被判为不合格。
func (k *Kernel) RegisterExternalManifest(
	sec *secplug.SecurityManifest,
	opts PluginRefOptions,
	eval Evaluator,
) ([]EnforcementPoint, error) {
	if k == nil {
		return nil, fmt.Errorf("kernel is required")
	}
	if sec == nil {
		return nil, fmt.Errorf("security manifest is required")
	}
	if eval == nil {
		return nil, fmt.Errorf("evaluator is required for external plugin %q", sec.PluginID)
	}
	ref, err := PluginRefFromSecurityManifest(sec, opts)
	if err != nil {
		return nil, err
	}
	if len(ref.Points) == 0 {
		// audit_sink / key_provider / session_service 这类旁路 kind 不占执行点。
		return nil, nil
	}

	registered := make([]EnforcementPoint, 0, len(ref.Points))
	for _, point := range ref.Points {
		if !point.Valid() {
			return registered, fmt.Errorf("external plugin %q declares invalid enforcement point %q", ref.PluginID, point)
		}
		if builtin, ok := k.BuiltinFor(point); ok && builtin.PluginID != ref.PluginID && !ref.OverridesBuiltin {
			// 清单没有声明接管意图 ⇒ 保留内置默认插件。
			continue
		}
		if err := k.RegisterExternal(point, ref, eval); err != nil {
			return registered, fmt.Errorf("register external plugin %q at %s: %w", ref.PluginID, point, err)
		}
		registered = append(registered, point)
	}
	return registered, nil
}

// BuiltinFor 返回该执行点上已注册的内置默认插件（没有则返回 false）。
// 外置插件的接管门禁用它判断「要不要让位」。
func (k *Kernel) BuiltinFor(point EnforcementPoint) (PluginRef, bool) {
	if k == nil {
		return PluginRef{}, false
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	b, ok := k.builtins[point]
	if !ok {
		return PluginRef{}, false
	}
	return b.ref, true
}
