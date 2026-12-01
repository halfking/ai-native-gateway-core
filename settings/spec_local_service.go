package settings

// CategoryLocalService groups settings for the local-inference-service
// auto-discovery feature (本地推理服务自动感知轮).
const CategoryLocalService Category = "local_service"

// LocalServiceSpecs returns all platform-scoped specs for the local-service
// auto-discovery feature.
//
// # 这组旋钮管什么
//
// 网关会周期性地探「本机（本容器）可达的候选端点」，认出跑着的是哪一种
// 本地推理运行时（ollama / llama.cpp / LM Studio / vLLM / MLX），把认出来的
// 服务幂等地写成 kind='local' 供应商，并触发既有的模型发现管线。
//
// ★ 默认值的选择理由：
//   - autoscan_enabled = true：感知本身**只读**，零副作用 ⇒ 默认开着。
//   - autoscan_interval_seconds = 300：本地服务起停是分钟级事件 ⇒ 5 分钟一轮足够。
//   - autostart_enabled = **false**：拉起进程是**有副作用**的动作（占端口、占内存、
//     可能与用户自己手动起的实例冲突）⇒ 默认不开，要开必须显式开。
func LocalServiceSpecs() []*Spec {
	return []*Spec{
		{
			Key:         "local_service.autoscan_enabled",
			Type:        TypeBool,
			Scope:       ScopePlatform,
			Category:    CategoryLocalService,
			Default:     true,
			Description: "是否周期自动扫描本地推理服务并注册为供应商",
			DangerLevel: Safe,
			HotReload:   true,
		},
		{
			Key:         "local_service.autoscan_interval_seconds",
			Type:        TypeInt,
			Scope:       ScopePlatform,
			Category:    CategoryLocalService,
			Default:     300,
			Min:         floatPtr(30),
			Max:         floatPtr(86400),
			Description: "本地推理服务自动扫描周期（秒）",
			Unit:        "秒",
			DangerLevel: Safe,
			HotReload:   true,
		},
		{
			Key:         "local_service.autostart_enabled",
			Type:        TypeBool,
			Scope:       ScopePlatform,
			Category:    CategoryLocalService,
			Default:     false,
			Description: "扫描发现本地推理服务未运行时是否自动拉起（仅对可机器化启动的运行时有效）",
			DangerLevel: Warning,
			HotReload:   true,
		},
		{
			Key:         "local_service.hosts",
			Type:        TypeString,
			Scope:       ScopePlatform,
			Category:    CategoryLocalService,
			Default:     "",
			Description: "本地推理服务候选主机（逗号分隔；留空＝按部署形态自动推导）",
			DangerLevel: Safe,
			HotReload:   true,
		},
	}
}
