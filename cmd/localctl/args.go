package main

import (
	"flag"
	"fmt"
	"strings"
)

// ★ 本文件解决一个**实测逮到的真实 CLI 缺口**（★ 2026-12-02 第 168 轮 ★）：
//
// ★ **现象**：★ `localctl start ollama --port 11435` ⇒ ★ `--port` **没生效** ★
//	（★ 实际去探的是默认端口 11434 ★、★ 输出还报「已在运行（…11434…）」★）
//
// ★ **根因**：★ Go 的 `flag` 包在遇到**第一个非 flag 参数**处就停止解析 ★
//	（★ 文档原话：★ "parsing stops after the first non-flag argument" ★）★
//	⇒ ⇒ ★ 而 `start` 的**位置参数是子命令名**（★ `ollama` ★）⇒ ⇒ ★
//	凡是写成「子命令名在前、flag 在后」的形态，★ **flag 全被静默丢弃** ★
//	⇒ ⇒ ★ 而**丢弃得毫无提示**（★ 连一句「未知 flag」都没有 ★）★
//	⇒ ⇒ ★ ⇒ 用户看到的结论与实际执行**完全相反** ★
//
// ★ **修法**：★ 解析前把 flag 参数**重排**到位置参数**之前**（★ 保持 flag 包
//	本身的语义不变、★ 只调顺序 ★）⇒ ⇒ ★ 两种书写顺序都成立 ★

// reorderFlagArgs 把 args 里的 flag 参数移到位置参数之前。
//
// ★ 语义（★ 与 flag 包一致 ★）：
//
//	① `--` 之后的一切都是位置参数（★ 原样保留在最后 ★）
//	② `-name=value` 与 `-name value` 都认
//	③ **bool flag 不吃下一个参数**（★ 否则那个参数会被悄悄吞掉 ★）
//	④ 未知 flag **原样留在 flag 区**（★ 让 flag 包自己报「flag provided but
//	   not defined」★ ⇒ ★ 不在这里猜、★ 不静默吞 ★）
func reorderFlagArgs(fs *flag.FlagSet, args []string) []string {
	var flags []string
	var positional []string
	dashSeen := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !dashSeen && a == "--" {
			// ★ `--` 之后的一切都是位置参数（★ 原样保留、★ 且保留 `--` 本身 ★
			//   ⇒ ★ flag 包解析到 `--` 就停、★ 不会把 `--not-a-flag` 当 flag ★）
			dashSeen = true
			positional = append(positional, args[i+1:]...)
			break
		}
		if len(a) > 1 && strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			// 该 flag 是不是「要吃一个值」的？
			name := strings.TrimLeft(a, "-")
			if idx := strings.Index(name, "="); idx >= 0 {
				name = name[:idx]
			}
			f := fs.Lookup(name)
			if f == nil {
				continue // 未知 flag ⇒ 交给 flag 包报错
			}
			if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
				continue // bool flag 不吃值
			}
			if !strings.Contains(a, "=") && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		positional = append(positional, a)
	}
	if dashSeen {
		return append(flags, append([]string{"--"}, positional...)...)
	}
	return append(flags, positional...)
}

// startArgs 是 `localctl start` 的解析结果。
type startArgs struct {
	// Kind 是运行时种类（★ 位置参数 ★）。
	Kind string
	// Port 是监听端口（★ 0 ＝ 运行时默认端口 ★）。
	Port int
	// Host 是监听地址。
	Host string
}

// parseStartArgs 解析 `localctl start` 的参数。
//
// ★ **为什么把它抽成函数**（★ 而不是留在 runStart 里 ★）：★ runStart 里
//
//	一旦解析失败就 `os.Exit` ⇒ ⇒ ★ **没法写测试** ★ ⇒ ⇒ ★ 抽出后
//	「flag 在位置参数之后」这条形态才能被**门**钉住 ★
func parseStartArgs(args []string) (startArgs, error) {
	fs := flag.NewFlagSet("start", flag.ContinueOnError)
	port := fs.Int("port", 0, "监听端口（0＝运行时默认端口）")
	host := fs.String("host", "127.0.0.1", "监听地址")
	if err := fs.Parse(reorderFlagArgs(fs, args)); err != nil {
		return startArgs{}, err
	}
	kind := ""
	if fs.NArg() > 0 {
		kind = strings.TrimSpace(fs.Arg(0))
	}
	if kind == "" {
		return startArgs{}, fmt.Errorf("用法：localctl start <kind> [--port N] [--host H]")
	}
	return startArgs{Kind: kind, Port: *port, Host: *host}, nil
}
