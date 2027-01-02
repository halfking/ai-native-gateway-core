package mcp

// error_kind.go — MCP 上游错误的统一归类枚举（2027-01-02 P0-3 主动探测 +
// 2027-W01 R3 被动面贯通）。
//
// 枚举取值（主动探测 adapterHealthCheckResult.ErrorKind 与被动面
// tools/call、转发面、tools/list 日志共用同一套）：
//
//	config       本地配置/请求装配失败（端点非法、JWT 签发失败、请求序列化失败）
//	timeout      超时（context 截止 / 网络超时）
//	network      网络层失败或未分类的传输错误
//	auth         上游 401/403
//	not_found    上游 404
//	rate_limit   上游 429
//	server       上游 5xx
//	http_status  其它非 2xx 状态
//	protocol     上游 2xx 但响应非法（空响应 / 响应 id 不匹配 / JSON 解码失败 /
//	             JSON-RPC 错误对象）
//	canceled     调用方取消（客户端断开不是上游故障证据，不写入探测快照）

import (
	"context"
	"encoding/json"
	"errors"
)

// classifyUpstreamCallError 把一次上游调用的错误归到上述枚举，并返回可用的
// HTTP 状态码（无则 0）。主动探测的 HTTP 状态归类复用 classifyAdapterProbeStatus，
// 保证两个面取值一致。
func classifyUpstreamCallError(err error) (kind string, status int) {
	if err == nil {
		return "", 0
	}
	var uerr *UpstreamHTTPError
	if errors.As(err, &uerr) {
		if uerr.Status >= 400 {
			return classifyAdapterProbeStatus(uerr.Status), uerr.Status
		}
		// 2xx 但响应非法（空体 / 响应 id 不匹配）：不是成功，也不是网络故障。
		return "protocol", uerr.Status
	}
	if errors.Is(err, context.Canceled) {
		return "canceled", 0
	}
	if isTimeout(err) {
		return "timeout", 0
	}
	var cfgErr *upstreamConfigError
	if errors.As(err, &cfgErr) {
		return "config", 0
	}
	var protoErr *upstreamProtocolError
	if errors.As(err, &protoErr) {
		return "protocol", 0
	}
	var rpcErr *RPCError
	if errors.As(err, &rpcErr) {
		return "protocol", 0
	}
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		return "protocol", 0
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		return "protocol", 0
	}
	return "network", 0
}
