package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"sort"

	pluginruntime "github.com/kaixuan/llm-gateway-go/plugin-runtime"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

// registerExternalSecurityPlugins 把每个插件的 security.json 映射成内核的
// PluginRef，并注册为**外置**安全插件。
//
// ★ 这是 F5 的最后一段闭环：清单此前只是被「加载并校验」，从没被内核消费；
//
//	现在清单 → PluginRef → 内核注册，外置插件的裁决才能真正参与仲裁。
//
// 门禁（全部由内核执行，桥接层不自己判断）：
//   - Bank 画像下未验签 ⇒ 拒绝注册（RegisterExternal）；
//   - 优先级低于在位插件（含内置默认插件）⇒ 拒绝注册；
//   - 清单未声明 overrides_builtin ⇒ 不接管内置点位，内置插件继续服务；
//   - 不健康 ⇒ 评估期按 secplug.RegistrationEligible 判为不合格。
//
// ★ 健康口径：当前以「进程已起来、socket 存在」为准（socket 路径由
//
//	supervisor / controller 提供）。真正的健康探针结果尚未接入内核，
//	属于 S-W4 的接线范围——这里不假装它已经接上了。
func registerExternalSecurityPlugins(
	k *seckernel.Kernel,
	manifests []*pluginruntime.Manifest,
	socketPathFor func(pluginID string) string,
) []string {
	if k == nil {
		return nil
	}
	policy := pluginruntime.SignaturePolicyFromEnv()
	cfg := k.Config()
	profile := seckernel.ProfileDefault
	if cfg.BankProfileActive() {
		profile = seckernel.ProfileBank
	}

	registered := make([]string, 0, len(manifests))
	for _, m := range manifests {
		if m == nil || m.Security == nil {
			continue
		}
		socketPath := ""
		if socketPathFor != nil {
			socketPath = pluginruntime.SocketPathFromPluginBase(socketPathFor(m.PluginID))
		}
		if socketPath == "" {
			// 插件没起来 ⇒ 没有可调用的进程 ⇒ 不注册（注册一个永远调不通的
			// 插件只会让评估期一直走失败仲裁）。
			slog.Warn("security_kernel: external security plugin has no running process, not registered",
				"plugin_id", m.PluginID)
			continue
		}

		client := pluginruntime.NewSecurityClient(socketPath)
		eval := securityPluginEvaluator(client, m.PluginID, m.Security.CapabilityID)

		// Bank 画像下 LoadManifest 已经用配置的公钥验过签 ⇒ 这里可以如实
		// 声明「已验签」；非 Bank 画像下没有验签 ⇒ 必须如实声明未验签，
		// 否则等于给插件自己发了一张合格证。
		signatureVerified := policy.RequireSignature && policy.PubkeyHex != ""

		points, err := k.RegisterExternalManifest(m.Security, seckernel.PluginRefOptions{
			Version:           m.PluginVersion,
			SignatureVerified: signatureVerified,
			Healthy:           true,
			Priority:          seckernel.DefaultExternalPluginPriority,
			Profile:           profile,
		}, eval)
		if err != nil {
			slog.Error("security_kernel: external security plugin registration rejected",
				"plugin_id", m.PluginID, "error", err)
			continue
		}
		if len(points) == 0 {
			slog.Info("security_kernel: external security plugin registered at no enforcement point",
				"plugin_id", m.PluginID, "kind", string(m.Security.Kind),
				"note", "the manifest does not declare overrides_builtin, so the built-in default plugin keeps the point")
			continue
		}
		pointNames := make([]string, 0, len(points))
		for _, p := range points {
			pointNames = append(pointNames, string(p))
		}
		sort.Strings(pointNames)
		slog.Info("security_kernel: external security plugin registered",
			"plugin_id", m.PluginID, "points", pointNames, "signature_verified", signatureVerified)
		registered = append(registered, m.PluginID)
	}
	sort.Strings(registered)
	return registered
}

// securityPluginEvaluator 把内核的一次评估转成对安全插件的一次 IPC 调用。
//
// ★ 失败（连接失败/插件报错/非法裁决）一律以 error 返回 ⇒ 内核按 PEP 规则
//
//	仲裁（Bank 画像下 fail-closed，default 画像下按既有 DecideFailure 语义
//	回退内置）⇒ 绝不会把「插件挂了」当成「放行」。
func securityPluginEvaluator(client *pluginruntime.SecurityClient, pluginID, capabilityID string) seckernel.Evaluator {
	return func(ctx context.Context, snap *seckernel.RequestSnapshot, req seckernel.EvalRequest) (seckernel.Verdict, error) {
		meta := req.Meta
		policyVersion := req.PolicyVersion
		profile := string(seckernel.ProfileDefault)
		if snap != nil {
			if snap.TenantID != "" {
				meta.TenantID = snap.TenantID
			}
			if snap.RequestID != "" {
				meta.RequestID = snap.RequestID
			}
			policyVersion = snap.PolicyVersion
			profile = string(snap.ProfileOf())
		}

		var payload json.RawMessage
		if req.Payload != nil {
			raw, err := json.Marshal(req.Payload)
			if err != nil {
				return seckernel.Verdict{}, err
			}
			payload = raw
		}

		verdict, err := client.Evaluate(ctx, pluginruntime.SecurityEvaluateRequest{
			Point:         string(req.Point),
			CapabilityID:  capabilityID,
			PluginID:      pluginID,
			TenantID:      meta.TenantID,
			RequestID:     meta.RequestID,
			Profile:       profile,
			PolicyVersion: policyVersion,
			Payload:       payload,
		})
		if err != nil {
			return seckernel.Verdict{}, err
		}
		return seckernel.Verdict{
			Point:         req.Point,
			Action:        seckernel.Action(verdict.Action),
			RuleIDs:       verdict.RuleIDs,
			Severity:      severityLabel(verdict.Severity),
			Reason:        verdict.Reason,
			PolicyVersion: policyVersion,
		}, nil
	}
}

// severityLabel 把 secplug 的整数严重度映射成内核使用的标签。
func severityLabel(severity int) string {
	switch severity {
	case 1:
		return "low"
	case 2:
		return "medium"
	case 3:
		return "high"
	default:
		return ""
	}
}
